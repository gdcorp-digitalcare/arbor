package postgres

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/domain"
)

// The session listing's statements (FindSessions, TallySessions): plain
// statements sent from Go, each built from the filters present, one text per
// shape, so no statement holds a `($n = '' OR col = $n)` and each shape is
// its own plan. They run under the pool's cache_describe mode (ParsePoolConfig,
// K-23): the server plans every call for its values, so no connection keeps
// the plan of a table that was young when it first ran the statement.

// pq builds the arguments of a statement: arg adds one and returns its
// placeholder, so a fragment may be written in any order.
type pq struct{ args []any }

func (q *pq) arg(v any) string {
	q.args = append(q.args, v)
	return "$" + strconv.Itoa(len(q.args))
}

// foldFrom and foldTo are translate's two alphabets: the ASCII letters,
// upper then lower case, and no others (domain.FoldASCII), so the text's
// folding is the same on every store whatever the database's locale (lower()
// would fold what the locale says).
const (
	foldFrom = `'ABCDEFGHIJKLMNOPQRSTUVWXYZ'`
	foldTo   = `'abcdefghijklmnopqrstuvwxyz'`
)

func folded(col string) string { return `translate(` + col + `, ` + foldFrom + `, ` + foldTo + `)` }

// agentsJoin is the lateral read of a session's agents the derived state
// is made from: one probe of agent_session_idx a session (an EXISTS in a
// CASE is planned as a hashed subplan that reads the whole agent table, every
// app's, once), none for a session that ended. Its columns are the facts the
// chip and the needs-me flag are read from, as domain.SessionStateOf and
// domain.SessionNeedsMe read the agents: a parked root, a turn open
// (domain.Receiving: a live lease, Agent.LeaseLive, whose holder is not empty
// and whose expiry is after now, and an epoch above the final one), a held
// call in the projection (domain.Shown(a).Held), a parked agent. now is the
// placeholder of the caller's time, never the database's.
func agentsJoin(now string) string {
	return ` CROSS JOIN LATERAL (SELECT
			bool_or((a.parent_id IS NULL OR a.parent_id = '') AND a.status = 'parked') AS root_parked,
			bool_or(a.lease_holder IS NOT NULL AND a.lease_holder <> '' AND a.lease_expires_at > ` + now + ` AND a.epoch > a.final_epoch) AS running,
			bool_or(` + heldSQL + `) AS held,
			bool_or(a.status = 'parked') AS any_parked
		FROM agent a WHERE a.session_id = s.id AND s.status NOT IN ('closed', 'archived')) g`
}

const (
	// heldSQL is an agent's projection holding a call (domain.Shown(a).Held).
	heldSQL = `CASE WHEN jsonb_typeof(a.projection -> 'held') = 'array' THEN jsonb_array_length(a.projection -> 'held') ELSE 0 END > 0`
	// chipSQL is the chip, as domain.SessionChip(domain.SessionStateOf(...)):
	// a closed or archived session is its status, a closing one idle; else a
	// parked root, a turn open, a held call, else idle (over agentsJoin's g).
	chipSQL = `CASE WHEN s.status IN ('closed', 'archived') THEN s.status
		WHEN s.status = 'closing' THEN 'idle'
		WHEN g.root_parked THEN 'parked'
		WHEN g.running THEN 'running'
		WHEN g.held THEN 'waiting'
		ELSE 'idle' END`
	// needsMeSQL is domain.SessionNeedsMe: an open session with an agent that
	// holds a call or is parked.
	needsMeSQL = `(s.status NOT IN ('closed', 'archived') AND coalesce(g.any_parked OR g.held, false))`
	// outcomeSQL is the outcome status a tally groups a session under
	// (domain.OutcomeOfSession).
	outcomeSQL = `CASE WHEN s.status IN ('closed', 'archived') THEN coalesce(s.outcome ->> 'status', '') ELSE '' END`
)

// joinFor is the agents' join a statement needs: the filter's needs-me, the
// listing's states, or the chip itself (chip).
func joinFor(q *pq, f domain.SessionFilter, tally, chip bool) string {
	if chip || f.NeedsMe || !tally && len(f.States) > 0 {
		return agentsJoin(q.arg(f.Now))
	}
	return ``
}

// sessionWhere is the WHERE clauses of a filter: every field but Limit, and
// but States and After when the listing's aggregate (tally) is read.
func sessionWhere(q *pq, f domain.SessionFilter, tally bool) []string {
	var out []string
	if f.App != "" {
		out = append(out, `s.app = `+q.arg(f.App))
	}
	switch f.Status {
	case "":
		out = append(out, `s.status <> 'archived'`)
	case domain.SessionStatusAll:
	default:
		out = append(out, `s.status = `+q.arg(string(f.Status)))
	}
	if f.ExternalID != "" {
		out = append(out, `s.external_id = `+q.arg(f.ExternalID))
	}
	if f.Partition != "" {
		out = append(out, `s.partition = `+q.arg(f.Partition))
	}
	if f.OriginApp != "" || f.OriginPartition != "" {
		// session_origin_idx's condition, stated: an import's origin names a
		// partition, which a parameter alone does not prove to a generic plan
		out = append(out, `s.origin_partition <> ''`)
		if f.OriginApp != "" {
			out = append(out, `s.origin_app = `+q.arg(f.OriginApp))
		}
		if f.OriginPartition != "" {
			out = append(out, `s.origin_partition = `+q.arg(f.OriginPartition))
		}
	}
	if len(f.Labels) > 0 {
		// labels @> uses the GIN index on session.labels
		out = append(out, `s.labels @> `+q.arg(mustJSON(f.Labels))+`::jsonb`)
	}
	if f.Participant != "" {
		// participants @> uses the GIN index on session.participants (a
		// subject's sessions), then the present ones
		out = append(out, `s.participants @> `+q.arg(mustJSON([]map[string]string{{"subject": f.Participant}}))+`::jsonb`,
			`EXISTS (SELECT 1 FROM jsonb_array_elements(s.participants) p WHERE p->>'subject' = `+q.arg(f.Participant)+` AND p->>'left_at' IS NULL)`)
	}
	if !f.ClosedBefore.IsZero() {
		out = append(out, `s.closed_at IS NOT NULL AND s.closed_at < `+q.arg(f.ClosedBefore))
	}
	if !f.ArchivedBefore.IsZero() {
		out = append(out, `s.archived_at IS NOT NULL AND s.archived_at < `+q.arg(f.ArchivedBefore))
	}
	if f.Kind != domain.SessionKindAny {
		// a replay is listed only when asked for (domain.SessionFilter.MatchesKind)
		out = append(out, `s.kind = `+q.arg(string(f.Kind.OrLive())))
	}
	if f.Revision != 0 {
		out = append(out, `s.revision = `+q.arg(f.Revision))
	}
	if f.Outcome != "" {
		out = append(out, `s.status IN ('closed', 'archived') AND s.outcome ->> 'status' = `+q.arg(f.Outcome))
	}
	if f.Text != "" {
		// the ASCII letters folded on both sides and no others, the pattern
		// escaped: the text is a literal (domain.SessionFilter.Text)
		lit := domain.LikeEscape(domain.FoldASCII(f.Text))
		prefix, within := q.arg(lit+"%"), q.arg("%"+lit+"%")
		out = append(out, `(`+folded(`s.id`)+` LIKE `+prefix+` ESCAPE '\' OR `+folded(`s.external_id`)+` LIKE `+within+` ESCAPE '\' OR EXISTS (SELECT 1 FROM jsonb_each_text(s.labels) l WHERE `+folded(`l.value`)+` LIKE `+within+` ESCAPE '\'))`)
	}
	if !f.CreatedFrom.IsZero() {
		out = append(out, `s.created_at >= `+q.arg(f.CreatedFrom))
	}
	if f.NeedsMe {
		out = append(out, needsMeSQL)
	}
	if tally {
		return out
	}
	if len(f.States) > 0 {
		out = append(out, `(`+chipSQL+`) = ANY(`+q.arg(f.States)+`::text[])`)
	}
	if f.After != nil {
		// the keyset of the listing's order (domain.SessionFilter.After)
		out = append(out, `(s.created_at, s.id) < (`+q.arg(f.After.CreatedAt)+`, `+q.arg(f.After.ID)+`)`)
	}
	return out
}

// statusIn is the positive set of statuses a status class reads, as an IN
// list of literals. The statuses are the domain's constants
// (domain.LiveSessionStatuses, EndedSessionStatuses), never input, so quoting
// them into the text is safe. A literal, not a parameter, is what lets the
// planner seek session_app_status_idx under any plan, generic included; a NOT
// IN could not be sought at all.
func statusIn(statuses []domain.SessionStatus) string {
	quoted := make([]string, len(statuses))
	for i, st := range statuses {
		quoted[i] = `'` + string(st) + `'`
	}
	return `s.status IN (` + strings.Join(quoted, `, `) + `)`
}

func whereOf(clauses []string) string {
	if len(clauses) == 0 {
		return ``
	}
	return ` WHERE ` + strings.Join(clauses, ` AND `)
}

// facetWhere is the clauses of the facets: the filter's App, Partition and
// Kind only (every status, the archived too).
func facetWhere(q *pq, f domain.SessionFilter) []string {
	return sessionWhere(q, domain.SessionFilter{App: f.App, Partition: f.Partition, Kind: f.Kind, Status: domain.SessionStatusAll}, true)
}

// The listing's statements, each its text and arguments: what the store
// sends, and what the plan tests (store/postgres/plans) explain.

func findSQL(f domain.SessionFilter) (string, []any) {
	limit := f.Limit
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	q := &pq{}
	join := joinFor(q, f, false, false)
	where := whereOf(sessionWhere(q, f, false))
	return `SELECT ` + sessionCols + ` FROM session s` + join + where + ` ORDER BY s.created_at DESC, s.id DESC LIMIT ` + q.arg(limit), q.args
}

// tallySQL is one pass of the counts: the matches of one status class, live
// (an agents' probe a session, over the rows that are not closed or archived)
// or ended (closed and archived: their chip is their status and their outcome
// the session's own, so no agents join at all), grouped by chip, outcome and
// needs-me with their count and first creation. With tq.Step it also groups by
// bucket (the index of the step a session falls in, floored: the epoch of the
// difference to tq.From in microseconds over the step's; negative before
// tq.From, which is Older, not a bucket), so the counts and the strip are one
// pass and the groups are summed in Go. The aggregate is a hash over a handful
// of groups, never a sort (the ended pass's inner query is a barrier for it).
func tallySQL(f domain.SessionFilter, tq domain.TallyQuery, live bool) (string, []any) {
	q := &pq{}
	idxCol, idxGroup := ``, ``
	if tq.Step > 0 {
		fromP, stepP := q.arg(tq.From.Truncate(time.Microsecond))+`::timestamptz`, q.arg(int64(tq.Step/time.Microsecond))+`::bigint::numeric`
		idxCol = `floor(extract(epoch FROM (s.created_at - ` + fromP + `)) * 1000000 / ` + stepP + `)::bigint AS idx, `
		idxGroup = `idx, `
	}
	var inner, join, barrier string
	var clauses []string
	if live {
		join = joinFor(q, f, true, true)
		clauses = append(sessionWhere(q, f, true), statusIn(domain.LiveSessionStatuses()))
		inner = idxCol + chipSQL + ` AS chip, '' AS outcome, ` + needsMeSQL + ` AS needs, s.created_at AS created_at`
	} else {
		nf := f
		nf.NeedsMe = false // an ended session needs nobody (domain.SessionNeedsMe)
		clauses = append(sessionWhere(q, nf, true), statusIn(domain.EndedSessionStatuses()))
		// OFFSET 0 keeps the inner query from being pulled up into the
		// aggregate: the planner then takes the bucket's group count as the
		// unknown it is (a few hundred), not as one a row of created_at, and
		// hashes the groups over the index-only scan of session_app_ended_idx
		// instead of sorting every row by a bucket it cannot read off the index
		// (at 90k ended sessions the sort spilled 2.5 MB to disk). It is a fence
		// in the statement, not a setting: without it
		// TestTheEndedCountsAreAnIndexOnlyScanOfTheEndedIndex
		// (store/postgres/plans) fails on the Sort under the aggregate.
		barrier = ` OFFSET 0`
		inner = idxCol + `s.status AS chip, coalesce(s.outcome ->> 'status', '') AS outcome, false AS needs, s.created_at AS created_at`
	}
	return `SELECT ` + idxGroup + `chip, outcome, needs, count(*)::bigint, min(created_at) FROM (SELECT ` + inner + ` FROM session s` + join + whereOf(clauses) + barrier + `) x GROUP BY ` + idxGroup + `chip, outcome, needs`, q.args
}

// oldestSQL is the oldest creation among the matches: the first entry of
// an index in creation order when the filter is the app's alone, a read of
// the matches otherwise; no agents join.
func oldestSQL(f domain.SessionFilter) (string, []any) {
	q := &pq{}
	join := joinFor(q, f, true, false) // a needs-me filter reads the agents' probe
	return `SELECT min(s.created_at) FROM session s` + join + whereOf(sessionWhere(q, f, true)), q.args
}

// tallyPasses reports whether a pass is read: the ended pass is skipped for a
// needs-me filter (an ended session never needs me).
func tallyPasses(f domain.SessionFilter) []bool {
	if f.NeedsMe {
		return []bool{true}
	}
	return []bool{true, false}
}

// olderSQL counts the matches created before tq.From.
func olderSQL(f domain.SessionFilter, tq domain.TallyQuery) (string, []any) {
	q := &pq{}
	join := joinFor(q, f, true, false)
	where := whereOf(append(sessionWhere(q, f, true), `s.created_at < `+q.arg(tq.From.Truncate(time.Microsecond))+`::timestamptz`))
	return `SELECT count(*)::bigint FROM session s` + join + where, q.args
}

func revisionsSQL(f domain.SessionFilter) (string, []any) {
	q := &pq{}
	join := joinFor(q, f, true, false)
	where := whereOf(sessionWhere(q, f, true))
	return `SELECT s.revision, s.status, count(*)::bigint FROM session s` + join + where + ` GROUP BY s.revision, s.status`, q.args
}

// partitionsSQL reads an app's partitions, at most one more than the facet
// holds: by a loose index scan along session_app_partition_idx (a recursive
// CTE, one probe of the index a partition) when the filter names an app and
// no partition; else the plain DISTINCT.
func partitionsSQL(f domain.SessionFilter) (string, []any) {
	q := &pq{}
	if f.App != "" && f.Partition == "" {
		app := q.arg(f.App)
		kind := ``
		if f.Kind != domain.SessionKindAny {
			kind = ` AND s.kind = ` + q.arg(string(f.Kind.OrLive()))
		}
		return `WITH RECURSIVE p(partition) AS (
			(SELECT s.partition FROM session s WHERE s.app = ` + app + ` AND s.partition > ''` + kind + ` ORDER BY s.partition LIMIT 1)
			UNION ALL
			SELECT (SELECT s.partition FROM session s WHERE s.app = ` + app + ` AND s.partition > p.partition` + kind + ` ORDER BY s.partition LIMIT 1) FROM p WHERE p.partition IS NOT NULL
		) SELECT partition FROM p WHERE partition IS NOT NULL LIMIT ` + q.arg(domain.MaxFacetPartitions+1), q.args
	}
	where := whereOf(append(facetWhere(q, f), `s.partition <> ''`))
	return `SELECT DISTINCT s.partition FROM session s` + where + ` ORDER BY s.partition LIMIT ` + q.arg(domain.MaxFacetPartitions+1), q.args
}

// placementsSQL counts an app's placements by a loose index scan along
// session_app_placement_idx when the filter names an app (the empty
// placement, the default one, counts as one); else the plain DISTINCT.
func placementsSQL(f domain.SessionFilter) (string, []any) {
	q := &pq{}
	if f.App == "" {
		return `SELECT count(DISTINCT s.placement)::bigint FROM session s` + whereOf(facetWhere(q, f)), q.args
	}
	app := q.arg(f.App)
	extra := ``
	if f.Partition != "" {
		extra += ` AND s.partition = ` + q.arg(f.Partition)
	}
	if f.Kind != domain.SessionKindAny {
		extra += ` AND s.kind = ` + q.arg(string(f.Kind.OrLive()))
	}
	return `WITH RECURSIVE p(placement) AS (
		(SELECT s.placement FROM session s WHERE s.app = ` + app + extra + ` ORDER BY s.placement LIMIT 1)
		UNION ALL
		SELECT (SELECT s.placement FROM session s WHERE s.app = ` + app + ` AND s.placement > p.placement` + extra + ` ORDER BY s.placement LIMIT 1) FROM p WHERE p.placement IS NOT NULL
	) SELECT count(*)::bigint FROM p WHERE placement IS NOT NULL`, q.args
}

// sinceSQL is the oldest creation of the facets' sessions (the first entry
// of session_app_created_idx, read backward, for an app).
func sinceSQL(f domain.SessionFilter) (string, []any) {
	q := &pq{}
	return `SELECT min(s.created_at) FROM session s` + whereOf(facetWhere(q, f)), q.args
}

// SessionStatement is one statement of the session listing as the store
// sends it, for the plan tests.
type SessionStatement struct {
	Name string
	SQL  string
	Args []any
}

// SessionStatements is the statements FindSessions sends for f ("page") and
// TallySessions for f and tq ("live", "ended", "oldest", "older", "revisions",
// "partitions", "placements", "since"), by the parts tq asks for.
func SessionStatements(f domain.SessionFilter, tq domain.TallyQuery) []SessionStatement {
	var out []SessionStatement
	add := func(name string, sql string, args []any) { out = append(out, SessionStatement{name, sql, args}) }
	sql, args := findSQL(f)
	add("page", sql, args)
	if tq.Counts || tq.Step > 0 {
		for _, live := range tallyPasses(f) {
			sql, args = tallySQL(f, tq, live)
			add(map[bool]string{true: "live", false: "ended"}[live], sql, args)
		}
	}
	if tq.Oldest && !tq.Counts {
		sql, args = oldestSQL(f)
		add("oldest", sql, args)
	}
	if tq.Step > 0 {
		sql, args = olderSQL(f, tq)
		add("older", sql, args)
	}
	if tq.ByRevision {
		sql, args = revisionsSQL(f)
		add("revisions", sql, args)
	}
	if tq.Facets {
		sql, args = partitionsSQL(f)
		add("partitions", sql, args)
		sql, args = placementsSQL(f)
		add("placements", sql, args)
		sql, args = sinceSQL(f)
		add("since", sql, args)
	}
	return out
}

// FindSessions implements domain.Sessions.
func (s *CoordinationStore) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	if err := f.Check(); err != nil {
		return nil, err
	}
	sql, args := findSQL(f)
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Session, error) { return scanSession(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// TallySessions implements domain.Sessions: the listing's aggregate, one
// statement a part asked for, each over the filter's WHERE (sessionWhere) and
// its derived chip (chipSQL) as of f.Now. The statements are not one
// snapshot: a session created between them is in the one and not the other.
func (s *CoordinationStore) TallySessions(ctx context.Context, f domain.SessionFilter, tq domain.TallyQuery) (domain.SessionTally, error) {
	if err := tq.Check(f); err != nil {
		return domain.SessionTally{}, err
	}
	tq = tq.Normalize()
	var out domain.SessionTally
	if tq.Counts || tq.Step > 0 {
		type gkey struct {
			chip, outcome string
			needs         bool
		}
		type bkey struct {
			idx           int64
			chip, outcome string
		}
		groups, buckets := map[gkey]int{}, map[bkey]int{}
		var oldest time.Time
		for _, live := range tallyPasses(f) {
			sql, args := tallySQL(f, tq, live)
			rows, err := s.pool.Query(ctx, sql, args...)
			if err != nil {
				return domain.SessionTally{}, mapErr(ctx, err)
			}
			type row struct {
				idx           int64
				chip, outcome string
				needs         bool
				n             int64
				first         time.Time
			}
			got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
				var x row
				if tq.Step > 0 {
					if err := r.Scan(&x.idx, &x.chip, &x.outcome, &x.needs, &x.n, &x.first); err != nil {
						return x, err
					}
					return x, nil
				}
				err := r.Scan(&x.chip, &x.outcome, &x.needs, &x.n, &x.first)
				return x, err
			})
			if err != nil {
				return domain.SessionTally{}, mapErr(ctx, err)
			}
			for _, x := range got {
				groups[gkey{x.chip, x.outcome, x.needs}] += int(x.n)
				if oldest.IsZero() || x.first.Before(oldest) {
					oldest = x.first
				}
				if tq.Step > 0 && x.idx >= 0 {
					buckets[bkey{x.idx, x.chip, x.outcome}] += int(x.n)
				}
			}
		}
		if tq.Counts {
			for k, n := range groups {
				out.Groups = append(out.Groups, domain.SessionTallyGroup{State: k.chip, Outcome: k.outcome, NeedsMe: k.needs, Count: n})
				out.Total += n
			}
			if out.Total > 0 {
				o := oldest.UTC()
				out.Oldest = &o
			}
		}
		if tq.Step > 0 {
			from := tq.From.Truncate(time.Microsecond)
			for k, n := range buckets {
				out.Buckets = append(out.Buckets, domain.SessionTallyBucket{State: k.chip, Outcome: k.outcome, Count: n, At: from.Add(time.Duration(k.idx) * tq.Step).UTC()})
			}
			sql, args := olderSQL(f, tq)
			var older int64
			if err := s.pool.QueryRow(ctx, sql, args...).Scan(&older); err != nil {
				return domain.SessionTally{}, mapErr(ctx, err)
			}
			out.Older = int(older)
		}
	}
	if tq.Oldest && !tq.Counts {
		sql, args := oldestSQL(f)
		var oldest *time.Time
		if err := s.pool.QueryRow(ctx, sql, args...).Scan(&oldest); err != nil {
			return domain.SessionTally{}, mapErr(ctx, err)
		}
		if oldest != nil {
			o := oldest.UTC()
			out.Oldest = &o
		}
	}
	if tq.ByRevision {
		sql, args := revisionsSQL(f)
		rows, err := s.pool.Query(ctx, sql, args...)
		if err != nil {
			return domain.SessionTally{}, mapErr(ctx, err)
		}
		out.Revisions, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.SessionTallyRevision, error) {
			var v domain.SessionTallyRevision
			var status string
			var n int64
			if err := r.Scan(&v.Revision, &status, &n); err != nil {
				return v, err
			}
			v.Status, v.Count = domain.SessionStatus(status), int(n)
			return v, nil
		})
		if err != nil {
			return domain.SessionTally{}, mapErr(ctx, err)
		}
	}
	if tq.Facets {
		if err := s.facets(ctx, f, &out); err != nil {
			return domain.SessionTally{}, err
		}
	}
	out.Sort()
	return out, nil
}

// facets reads the listing's facets into out: the app's partitions and
// placements (loose index scans, partitionsSQL and placementsSQL), and its
// first creation.
func (s *CoordinationStore) facets(ctx context.Context, f domain.SessionFilter, out *domain.SessionTally) error {
	sql, args := partitionsSQL(f)
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return mapErr(ctx, err)
	}
	partitions, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return mapErr(ctx, err)
	}
	// the database's collation orders them for the cut; the facet's order is
	// bytes, as every other store's
	sort.Strings(partitions)
	if len(partitions) > domain.MaxFacetPartitions {
		partitions, out.MorePartitions = partitions[:domain.MaxFacetPartitions], true
	}
	out.Partitions = partitions

	var placements int64
	sql, args = placementsSQL(f)
	if err := s.pool.QueryRow(ctx, sql, args...).Scan(&placements); err != nil {
		return mapErr(ctx, err)
	}
	out.Placements = int(placements)

	var since *time.Time
	sql, args = sinceSQL(f)
	if err := s.pool.QueryRow(ctx, sql, args...).Scan(&since); err != nil {
		return mapErr(ctx, err)
	}
	if since != nil {
		u := since.UTC()
		out.Since = &u
	}
	return nil
}
