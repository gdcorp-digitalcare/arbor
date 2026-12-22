package postgres

import (
	"context"
	"sort"
)

// Maintenance is what the server says about the upkeep of the node's
// tables (docs/read-write.md §4.6): whether its autovacuum runs and it
// collects statistics, which tables of the node's schema have autovacuum
// disabled by storage parameter, and which have grown past a page and
// were never analyzed. A part the node's role could not read is not
// answered: its …Unknown field says why, and its value says nothing (never
// "off", never "never analyzed").
type Maintenance struct {
	// Autovacuum is the server's autovacuum setting; AutovacuumUnknown
	// says why it was not read ("" when it was).
	Autovacuum        bool
	AutovacuumUnknown string
	// TrackCounts is whether the server collects table statistics
	// (track_counts); TrackCountsUnknown says why it was not read.
	TrackCounts        bool
	TrackCountsUnknown string
	// Schema is the schema the read resolved, the one the pool's
	// connections create and find the tables in (current_schema(), as the
	// migrations do); "" when the role resolves none.
	Schema string
	// Disabled is the schema's tables with autovacuum_enabled false by
	// storage parameter, by name, sorted; DisabledUnknown says why they
	// were not read.
	Disabled        []string
	DisabledUnknown string
	// NeverAnalyzed is the schema's tables of more than one block on disk
	// (pg_relation_size, never pg_class.relpages, which only VACUUM,
	// ANALYZE and CREATE INDEX set) and neither a last analyze nor a last
	// autoanalyze (pg_stat_user_tables), by name, sorted;
	// NeverAnalyzedUnknown says why they were not read.
	NeverAnalyzed        []string
	NeverAnalyzedUnknown string
}

// Maintenance reads the server's account of the upkeep of the node's
// tables in one round trip. It is not on any kernel path: the composition
// root's background service reads it once the node runs and every few
// minutes, never in the boot, and its node's warnings read the answer it
// keeps.
//
// What a role can read was established on Postgres 17 (TestMaintenance_ARoleWithNoRights):
// any role reads both settings, every table's storage parameters and pages
// (pg_class) and every table's analyze times (pg_stat_user_tables, whose
// values Postgres does not hide by owner), so no right beyond PUBLIC's is
// needed. A role with USAGE on no schema of its search_path resolves none
// (current_schema() is null), and then the tables are not answered. A
// server that collects no statistics (track_counts off) records no
// analyze, so the never-analyzed list is not answered either.
func (s *CoordinationStore) Maintenance(ctx context.Context) (Maintenance, error) {
	var (
		autovacuum, trackCounts, schema *string
		disabled, never                 []string
	)
	err := s.pool.QueryRow(ctx, maintenanceSQL).Scan(&autovacuum, &trackCounts, &schema, &disabled, &never)
	if err != nil {
		return Maintenance{}, mapErr(ctx, err)
	}
	var m Maintenance
	m.Autovacuum, m.AutovacuumUnknown = settingOn("autovacuum", autovacuum)
	m.TrackCounts, m.TrackCountsUnknown = settingOn("track_counts", trackCounts)
	if schema == nil {
		why := "the node's role resolves no schema (current_schema() is null: it has USAGE on no schema of its search_path); grant it USAGE on the node's schema"
		m.DisabledUnknown, m.NeverAnalyzedUnknown = why, why
		return m, nil
	}
	m.Schema = *schema
	m.Disabled = sorted(disabled)
	switch {
	case m.TrackCountsUnknown != "":
		m.NeverAnalyzedUnknown = "whether the server collects statistics could not be read (" + m.TrackCountsUnknown + "), and without them no analyze is recorded"
	case !m.TrackCounts:
		m.NeverAnalyzedUnknown = "the server collects no statistics (track_counts is off), so no analyze is recorded"
	default:
		m.NeverAnalyzed = sorted(never)
	}
	return m, nil
}

// sorted is names sorted, nil for none.
func sorted(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return names
}

// settingOn reads a boolean setting as current_setting(name, true) gave
// it: on or off, or why it says neither (null for a setting the server
// does not have).
func settingOn(name string, v *string) (bool, string) {
	switch {
	case v == nil:
		return false, "the server does not report " + name
	case *v == "on":
		return true, ""
	case *v == "off":
		return false, ""
	}
	return false, "the server reports " + name + " as " + *v
}

// maintenanceSQL is Maintenance's one statement: the two settings, the
// schema the connection resolves, and of its ordinary tables those with
// autovacuum_enabled false by storage parameter (any spelling Postgres
// takes as false: off, false, 0, no) and those past a block on disk with
// no analyze, by hand or automatic, recorded. pg_relation_size opens each
// table under ACCESS SHARE: beside a writer it reads at once, but behind a
// transaction holding a table under ACCESS EXCLUSIVE (an ALTER TABLE, a
// TRUNCATE) it waits until that ends, bounded by the caller's context. Each list is empty, never
// null, when no table is in it (Maintenance makes it nil).
const maintenanceSQL = `
SELECT current_setting('autovacuum', true),
       current_setting('track_counts', true),
       current_schema(),
       coalesce((SELECT array_agg(c.relname::text)
                   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
                  WHERE n.nspname = current_schema() AND c.relkind = 'r'
                    AND EXISTS (SELECT 1 FROM unnest(c.reloptions) o
                                 WHERE split_part(o, '=', 1) = 'autovacuum_enabled'
                                   AND NOT split_part(o, '=', 2)::boolean)), '{}'),
       coalesce((SELECT array_agg(c.relname::text)
                   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
                   JOIN pg_stat_user_tables st ON st.relid = c.oid
                  WHERE n.nspname = current_schema() AND c.relkind = 'r'
                    AND pg_relation_size(c.oid) > current_setting('block_size')::int
                    AND st.last_analyze IS NULL AND st.last_autoanalyze IS NULL), '{}')`
