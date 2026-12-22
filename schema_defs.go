package arbor

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/domain"
)

// What the schema check compares beyond a table's columns and its indexes
// (schema_check.go): the rest of what a CREATE TABLE says. Every difference
// is conflict.schema_outdated, one detail each, naming the table and the
// column or constraint with what was expected and what was found.
//
// SQLite: the table's own statement in sqlite_master, as written, comments
// removed and whitespace collapsed (it holds the defaults, the CHECKs, the
// UNIQUEs, the foreign keys and the collations); detail field <table>, code
// "definition".
//
// Postgres, read from the catalogs alone, never through a function that opens
// the table (pg_get_expr, pg_get_constraintdef, pg_get_serial_sequence take a
// lock on it; a table held exclusively by a migration would stop the open):
//
//	default        <table>.<column>      pg_attrdef.adbin, the stored node tree
//	check          <table>.<constraint>  pg_constraint.conbin, the stored node tree
//	unique         <table>.<constraint>  conkey as column names
//	foreign_key    <table>.<constraint>  conkey, confrelid's name, confkey as names, the actions, the match
//	collation      <table>.<column>      attcollation as pg_collation's name
//	identity       <table>.<column>      attidentity
//	sequence       <name>                pg_sequence: type, start, increment, max, min, cache, cycle, and the column that owns it (pg_depend; none for one no table owns, as ledger_pos)
//	invalid_index  <table>.<index>       indisvalid false (a failed CREATE INDEX CONCURRENTLY leaves one)
//
// A node tree is compared for equality and never printed (its detail says
// the default or the check differs from the one this Arbor creates; the
// expected one is this binary's DDL). It carries three things that may differ
// between the live schema and the throwaway one the DDL is run in: a column's
// number (a database whose column was dropped, or added later, numbers its
// columns otherwise: replaced by the column's name, in these trees and in the
// indexes'), a regclass constant's oid (nextval('t_id_seq'::regclass) of a
// serial column: replaced by the sequence's name, which pg_depend gives for
// the default) and a location (a byte offset into the statement before
// Postgres 16, -1 from 16: rewritten to -1). Types, operators and functions
// are oids of pg_catalog, the same in every schema. A type of a store's own
// would break that (TestSchemaDefs_NoPostgresStoreCreatesWhatTheCheckDoesNotCompare).
// Nothing else the readers use depends on a server version: the catalogs
// they read (pg_attrdef, pg_constraint, pg_collation, pg_sequence, pg_depend,
// pg_index; attgenerated, attidentity, indisvalid) all exist from Postgres
// 12, and the only tree field newer than that (varnullingrels, 16) is the
// same text on both sides of one server. The location rewrite is tested on
// the text; the readers have been run on 17 only.
//
// Not compared, and guarded by the test named above (it fails the day a store
// creates one): triggers, types and domains of a store's own, extensions,
// unlogged tables, storage options, exclusion constraints, row security and
// policies, rules beside a view's own, extended statistics, comments,
// collations and functions of a store's own (the kernel's routines are the
// routine check's). A statement of any of them in a store's DDL also fails
// TestEveryPostgresDDLRunsInTheThrowawaySchemaWhole, since runsInThrowaway
// skips it. Also not compared: a sequence the live schema has that this
// store's DDL does not, and the rest of a table the column check already
// names.

// defKey names one definition: a kind (the detail's code), a table and a name
// (a column, a constraint, an index; a sequence has no table).
type defKey struct{ kind, table, name string }

func (k defKey) field() string {
	if k.table == "" || k.kind == "sequence" {
		return k.name
	}
	return k.table + "." + k.name
}

// defsShape is those definitions of one schema, each as a comparable text.
type defsShape map[defKey]string

var (
	varattnoRE = regexp.MustCompile(`:(varattno|varattnosyn) (\d+)`)
	locationRE = regexp.MustCompile(`:location -?\d+`)
	regclassRE = regexp.MustCompile(`(:consttype 2205 [^\]]*?:constvalue \d+ )\[[^\]]*\]`)
)

// namedTree is a stored node tree with the column numbers of its Vars as the
// table's column names and each regclass constant as the name of a sequence
// (seqs, in order).
func namedTree(tree string, columns map[int]string, seqs []string) string {
	// from Postgres 16 a stored tree's locations are -1; before, they are byte
	// offsets into the statement that made it, which differ with how the DDL
	// was laid out (the throwaway's comes through splitSQL)
	tree = locationRE.ReplaceAllString(tree, ":location -1")
	tree = varattnoRE.ReplaceAllStringFunc(tree, func(m string) string {
		parts := varattnoRE.FindStringSubmatch(m)
		n, _ := strconv.Atoi(parts[2])
		if name, ok := columns[n]; ok {
			return ":" + parts[1] + " " + name
		}
		return m
	})
	i := 0
	return regclassRE.ReplaceAllStringFunc(tree, func(m string) string {
		head := regclassRE.FindStringSubmatch(m)[1]
		name := "?"
		if i < len(seqs) {
			name = seqs[i]
		}
		i++
		return head + "[ sequence " + name + " ]"
	})
}

// readColumnNumbers is the names of the columns of schema's tables by table and
// number (a dropped column's number is not in it).
func readColumnNumbers(ctx context.Context, tx pgx.Tx, schema string) (map[string]map[int]string, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname, a.attnum::int, a.attname
  FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
 WHERE c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped
   AND c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`, schema)
	if err != nil {
		return nil, schemaFail(ctx, "read postgres column numbers", err)
	}
	defer rows.Close()
	out := map[string]map[int]string{}
	for rows.Next() {
		var table, column string
		var num int
		if err := rows.Scan(&table, &num, &column); err != nil {
			return nil, schemaFail(ctx, "read postgres column numbers", err)
		}
		if out[table] == nil {
			out[table] = map[int]string{}
		}
		out[table][num] = column
	}
	if err := rows.Err(); err != nil {
		return nil, schemaFail(ctx, "read postgres column numbers", err)
	}
	return out, nil
}

func readPostgresDefs(ctx context.Context, tx pgx.Tx, schema string) (defsShape, error) {
	out := defsShape{}
	fail := func(what string, err error) (defsShape, error) {
		return nil, schemaFail(ctx, "read postgres "+what, err)
	}

	columns, err := readColumnNumbers(ctx, tx, schema)
	if err != nil {
		return nil, err
	}

	queries := []string{
		`SELECT c.relname, a.attname, a.attgenerated::text, d.adbin::text,
       coalesce((SELECT array_agg(sc.relname::text ORDER BY sc.relname) FROM pg_depend dp JOIN pg_class sc ON sc.oid = dp.refobjid
                  WHERE dp.classid = 2604 AND dp.objid = d.oid AND dp.refclassid = 1259 AND sc.relkind = 'S'), '{}')
  FROM pg_attrdef d
  JOIN pg_class c ON c.oid = d.adrelid
  JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
 WHERE c.relkind IN ('r', 'p') AND c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`,
		`SELECT c.relname, k.conname, k.contype::text, coalesce(k.conbin::text, ''),
       coalesce((SELECT string_agg(a.attname::text, ',' ORDER BY u.ord) FROM unnest(k.conkey) WITH ORDINALITY u(attnum, ord)
                  JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = u.attnum), ''),
       coalesce(fc.relname::text, ''),
       coalesce((SELECT string_agg(a.attname::text, ',' ORDER BY u.ord) FROM unnest(k.confkey) WITH ORDINALITY u(attnum, ord)
                  JOIN pg_attribute a ON a.attrelid = k.confrelid AND a.attnum = u.attnum), ''),
       k.confupdtype::text, k.confdeltype::text, k.confmatchtype::text,
       k.condeferrable, k.condeferred, k.convalidated
  FROM pg_constraint k
  JOIN pg_class c ON c.oid = k.conrelid
  LEFT JOIN pg_class fc ON fc.oid = k.confrelid
 WHERE k.contype IN ('c', 'u', 'f') AND c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`,
		`SELECT c.relname, a.attname, coalesce(co.collname::text, ''), a.attidentity::text
  FROM pg_attribute a
  JOIN pg_class c ON c.oid = a.attrelid
  LEFT JOIN pg_collation co ON co.oid = a.attcollation
 WHERE c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped
   AND (a.attcollation <> 0 OR a.attidentity <> '')
   AND c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`,
		`SELECT c.relname, s.seqtypid::regtype::text, s.seqstart, s.seqincrement, s.seqmax, s.seqmin, s.seqcache, s.seqcycle,
       coalesce(ot.relname::text, ''), coalesce(oa.attname::text, ''), coalesce(dp.deptype::text, '')
  FROM pg_sequence s
  JOIN pg_class c ON c.oid = s.seqrelid
  LEFT JOIN pg_depend dp ON dp.classid = 1259 AND dp.objid = s.seqrelid AND dp.refclassid = 1259 AND dp.deptype IN ('a', 'i')
  LEFT JOIN pg_class ot ON ot.oid = dp.refobjid
  LEFT JOIN pg_attribute oa ON oa.attrelid = dp.refobjid AND oa.attnum = dp.refobjsubid
 WHERE c.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`,
		`SELECT tc.relname, ic.relname
  FROM pg_index i JOIN pg_class ic ON ic.oid = i.indexrelid JOIN pg_class tc ON tc.oid = i.indrelid
 WHERE NOT i.indisvalid AND ic.relnamespace = (SELECT oid FROM pg_namespace WHERE nspname = $1)`,
	}
	// one round trip for these reads: they are catalog rows alone
	var batch pgx.Batch
	for _, q := range queries {
		batch.Queue(q, schema)
	}
	br := tx.SendBatch(ctx, &batch)
	defer br.Close()

	// defaults (and the expression of a generated column); a default that
	// calls nextval names its sequence through pg_depend (classid 2604 is
	// pg_attrdef, refclassid 1259 pg_class)
	rows, err := br.Query()
	if err != nil {
		return fail("defaults", err)
	}
	for rows.Next() {
		var table, column, generated, tree string
		var seqs []string
		if err := rows.Scan(&table, &column, &generated, &tree, &seqs); err != nil {
			rows.Close()
			return fail("defaults", err)
		}
		def := namedTree(tree, columns[table], seqs)
		if generated != "" {
			def = "generated " + generated + " " + def
		}
		out[defKey{"default", table, column}] = def
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail("defaults", err)
	}

	// check, unique and foreign-key constraints
	rows, err = br.Query()
	if err != nil {
		return fail("constraints", err)
	}
	for rows.Next() {
		var table, name, typ, tree, cols, refTable, refCols, upd, del, match string
		var deferrable, deferred, validated bool
		if err := rows.Scan(&table, &name, &typ, &tree, &cols, &refTable, &refCols, &upd, &del, &match, &deferrable, &deferred, &validated); err != nil {
			rows.Close()
			return fail("constraints", err)
		}
		flags := ""
		if deferrable {
			flags += " DEFERRABLE"
		}
		if deferred {
			flags += " INITIALLY DEFERRED"
		}
		if !validated {
			flags += " NOT VALID"
		}
		switch typ {
		case "c":
			out[defKey{"check", table, name}] = namedTree(tree, columns[table], nil) + flags
		case "u":
			out[defKey{"unique", table, name}] = "UNIQUE (" + cols + ")" + flags
		case "f":
			out[defKey{"foreign_key", table, name}] = fmt.Sprintf("FOREIGN KEY (%s) REFERENCES %s (%s) ON UPDATE %s ON DELETE %s MATCH %s%s",
				cols, refTable, refCols, fkAction(upd), fkAction(del), fkMatch(match), flags)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail("constraints", err)
	}

	// collations and identity columns
	rows, err = br.Query()
	if err != nil {
		return fail("collations", err)
	}
	for rows.Next() {
		var table, column, collation, identity string
		if err := rows.Scan(&table, &column, &collation, &identity); err != nil {
			rows.Close()
			return fail("collations", err)
		}
		if collation != "" {
			out[defKey{"collation", table, column}] = collation
		}
		if identity != "" {
			out[defKey{"identity", table, column}] = map[string]string{"a": "GENERATED ALWAYS AS IDENTITY", "d": "GENERATED BY DEFAULT AS IDENTITY"}[identity]
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail("collations", err)
	}

	// sequences
	rows, err = br.Query()
	if err != nil {
		return fail("sequences", err)
	}
	for rows.Next() {
		var name, typ, owner, ownerCol, depType string
		var start, incr, max, min, cache int64
		var cycle bool
		if err := rows.Scan(&name, &typ, &start, &incr, &max, &min, &cache, &cycle, &owner, &ownerCol, &depType); err != nil {
			rows.Close()
			return fail("sequences", err)
		}
		cyc := "NO CYCLE"
		if cycle {
			cyc = "CYCLE"
		}
		owned := "OWNED BY NONE"
		if owner != "" {
			owned = "OWNED BY " + owner + "." + ownerCol
			if depType == "i" {
				owned += " (identity)"
			}
		}
		// keyed by the table that owns it, so a table the column check
		// refuses takes its sequences with it; one no table owns has none
		out[defKey{"sequence", owner, name}] = fmt.Sprintf("AS %s START %d INCREMENT %d MINVALUE %d MAXVALUE %d CACHE %d %s %s", typ, start, incr, min, max, cache, cyc, owned)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail("sequences", err)
	}

	// indexes a failed build left invalid
	rows, err = br.Query()
	if err != nil {
		return fail("invalid indexes", err)
	}
	for rows.Next() {
		var table, index string
		if err := rows.Scan(&table, &index); err != nil {
			rows.Close()
			return fail("invalid indexes", err)
		}
		out[defKey{"invalid_index", table, index}] = "invalid (a CREATE INDEX CONCURRENTLY failed or was cancelled): drop it"
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fail("invalid indexes", err)
	}
	return out, nil
}

func fkAction(c string) string {
	switch c {
	case "a":
		return "NO ACTION"
	case "r":
		return "RESTRICT"
	case "c":
		return "CASCADE"
	case "n":
		return "SET NULL"
	case "d":
		return "SET DEFAULT"
	}
	return c
}

func fkMatch(c string) string {
	switch c {
	case "f":
		return "FULL"
	case "p":
		return "PARTIAL"
	case "s":
		return "SIMPLE"
	}
	return c
}

// shapeDiffTables is the tables of expected whose columns live lacks or holds
// otherwise: the column check names them, and what depends on a column that
// is not there (its default, a constraint on it, its index) is not named again.
func shapeDiffTables(expected, live schemaShape) map[string]bool {
	out := map[string]bool{}
	for t, cols := range expected {
		have, ok := live[t]
		if !ok || len(have) != len(cols) {
			out[t] = true
			continue
		}
		for c, sig := range cols {
			if have[c] != sig {
				out[t] = true
				break
			}
		}
	}
	return out
}

// treeKinds are the definitions held as a stored node tree, which a person
// cannot read and is never printed: the detail says it differs, and the
// expected definition is this binary's DDL.
var treeKinds = map[string]string{"default": "its default", "check": "the check constraint"}

// diffDefs lists the definitions expected has that live lacks or holds
// otherwise, and those live has on a table expected has (not in skip) that
// expected does not. A sequence is found by its name, whoever owns it in live
// (a sequence detached from its column differs by its owner); one live has
// that expected does not is not a difference, since which store made it is
// not known. An index live holds invalid is named whether or not its table
// is refused for another reason: a failed index build is its own finding.
func diffDefs(expected, live defsShape, tables schemaShape, skip map[string]bool) []domain.Detail {
	liveSeq := map[string]string{}
	for k, v := range live {
		if k.kind == "sequence" {
			liveSeq[k.name] = v
		}
	}
	var keys []defKey
	for k := range expected {
		keys = append(keys, k)
	}
	for k := range live {
		if _, ok := expected[k]; ok || k.kind == "sequence" {
			continue
		}
		if _, mine := tables[k.table]; mine {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.table != b.table {
			return a.table < b.table
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.kind < b.kind
	})
	var out []domain.Detail
	for _, k := range keys {
		if skip[k.table] && k.kind != "invalid_index" {
			continue
		}
		want, wantOK := expected[k]
		have, haveOK := live[k]
		if k.kind == "sequence" {
			have, haveOK = liveSeq[k.name]
		}
		switch label, tree := treeKinds[k.kind]; {
		case k.kind == "invalid_index":
			if haveOK {
				out = append(out, domain.SchemaDiff(k.field(), k.kind, "index "+k.name+" on "+k.table+" is "+have))
			}
		case wantOK && haveOK && want == have:
		case tree && !haveOK:
			out = append(out, domain.SchemaDiff(k.field(), k.kind, label+" is missing"))
		case tree && !wantOK:
			out = append(out, domain.SchemaDiff(k.field(), k.kind, label+" is not one this Arbor creates"))
		case tree:
			out = append(out, domain.SchemaDiff(k.field(), k.kind, label+" differs from the one this Arbor creates"))
		case !haveOK:
			out = append(out, domain.SchemaDiff(k.field(), k.kind, "expected "+brief(want)+", found none"))
		case !wantOK:
			out = append(out, domain.SchemaDiff(k.field(), k.kind, "expected none, found "+brief(have)+": this Arbor does not create it"))
		default:
			out = append(out, domain.SchemaDiff(k.field(), k.kind, "expected "+brief(want)+", found "+brief(have)))
		}
	}
	return out
}

// brief is s shortened, at a rune, to a line a person can read in a refusal.
func brief(s string) string {
	const max = 140
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "..."
	}
	return s
}

// excerpts is a and b each cut to a window around where they first differ,
// the cuts on rune boundaries.
func excerpts(a, b string) (string, string) {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	cut := func(s string) string {
		from, to := runeStart(s, i-40), runeStart(s, i+80)
		pre, post := "", ""
		if from > 0 {
			pre = "..."
		}
		if to < len(s) {
			post = "..."
		}
		return pre + s[from:to] + post
	}
	return cut(a), cut(b)
}

// runeStart is i moved down, within s, to the start of a rune (and to len(s)
// when it is past the end).
func runeStart(s string, i int) int {
	if i <= 0 {
		return 0
	}
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// normalizeDDL is a statement of a table as written with its comments taken
// out and its whitespace collapsed, and none left beside a parenthesis or a
// comma, but inside a quoted string or identifier: a change of how the DDL is
// laid out is not a difference.
func normalizeDDL(stmt string) string {
	stmt = strings.Join(splitSQL(stmt), " ")
	// outside quotes only: collapse whitespace, then close up (, ) and ,
	parts := splitQuoted(stmt)
	var out strings.Builder
	for _, p := range parts {
		if p.quoted {
			out.WriteString(p.text)
			continue
		}
		t := strings.Join(strings.Fields(p.text), " ")
		if p.text != "" && strings.TrimLeft(p.text, " \t\r\n") != p.text {
			t = " " + t
		}
		if p.text != "" && strings.TrimRight(p.text, " \t\r\n") != p.text {
			t += " "
		}
		for _, r := range []string{" (", "( ", " )", ") ", " ,", ", "} {
			for strings.Contains(t, r) {
				t = strings.ReplaceAll(t, r, strings.TrimSpace(r))
			}
		}
		out.WriteString(t)
	}
	return strings.TrimSpace(out.String())
}

type sqlPart struct {
	text   string
	quoted bool
}

// splitQuoted cuts s into its quoted strings and identifiers and what lies
// between them.
func splitQuoted(s string) []sqlPart {
	var parts []sqlPart
	last := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c != '\'' && c != '"' {
			i++
			continue
		}
		j := i + 1
		for j < len(s) {
			if s[j] == c {
				if j+1 < len(s) && s[j+1] == c {
					j += 2
					continue
				}
				break
			}
			j++
		}
		if j < len(s) {
			j++
		}
		if i > last {
			parts = append(parts, sqlPart{s[last:i], false})
		}
		parts = append(parts, sqlPart{s[i:j], true})
		i, last = j, j
	}
	if last < len(s) {
		parts = append(parts, sqlPart{s[last:], false})
	}
	return parts
}

// sqliteTableSQL is every table's statement of db, normalized.
func sqliteTableSQL(ctx context.Context, db *sql.DB) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name, sql FROM sqlite_master
 WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND sql IS NOT NULL`)
	if err != nil {
		return nil, schemaFail(ctx, "read sqlite table definitions", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, def string
		if err := rows.Scan(&name, &def); err != nil {
			return nil, schemaFail(ctx, "read sqlite table definitions", err)
		}
		out[name] = normalizeDDL(def)
	}
	if err := rows.Err(); err != nil {
		return nil, schemaFail(ctx, "read sqlite table definitions", err)
	}
	return out, nil
}

// diffTableSQL lists the tables of expected (not in skip) whose statement
// live holds otherwise.
func diffTableSQL(expected, live map[string]string, skip map[string]bool) []domain.Detail {
	var names []string
	for n := range expected {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []domain.Detail
	for _, n := range names {
		have, ok := live[n]
		if !ok || skip[n] || have == expected[n] {
			continue
		}
		w, h := excerpts(expected[n], have)
		out = append(out, domain.SchemaDiff(n, "definition", "its definition differs from the one this Arbor creates: expected "+w+", found "+h))
	}
	return out
}
