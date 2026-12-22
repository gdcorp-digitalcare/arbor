package sqlite

import (
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The session listing's statements (FindSessions, TallySessions): each is
// built from the filters present, one text per shape, so no statement holds a
// `(? = '' OR col = ?)` and each shape is its own plan. A fragment is its
// text and its arguments, joined in the order of the text.

// sq builds a statement and its arguments left to right.
type sq struct {
	b    strings.Builder
	args []any
}

func (q *sq) add(text string, args ...any) *sq {
	q.b.WriteString(text)
	q.args = append(q.args, args...)
	return q
}

func (q *sq) String() string { return q.b.String() }

// The fragments of the derived state, as the listing's SQL writes them.
const (
	// the chip's CASE, as domain.SessionChip(domain.SessionStateOf(...)): a
	// closed or archived session is its status, a closing one idle; else a
	// parked root, a turn open (domain.Receiving: a live lease, domain.Agent
	// .LeaseLive, whose holder is not empty and whose expiry is after now, and
	// an epoch above the final one), a held call in an agent's projection
	// (domain.Shown(a).Held), else idle. Its one argument is now, in
	// nanoseconds: the caller's, never the database's.
	chipSQL = `CASE WHEN s.status IN ('closed', 'archived') THEN s.status
		WHEN s.status = 'closing' THEN 'idle'
		WHEN EXISTS (SELECT 1 FROM agent a INDEXED BY agent_session_idx WHERE a.session_id = s.id AND a.parent_id = '' AND a.status = 'parked') THEN 'parked'
		WHEN EXISTS (SELECT 1 FROM agent a INDEXED BY agent_session_idx WHERE a.session_id = s.id AND a.lease_holder <> '' AND a.lease_expires_at > ? AND a.epoch > a.final_epoch) THEN 'running'
		WHEN EXISTS (SELECT 1 FROM agent a INDEXED BY agent_session_idx WHERE a.session_id = s.id AND coalesce(json_array_length(a.projection, '$.held'), 0) > 0) THEN 'waiting'
		ELSE 'idle' END`
	// needsMeSQL is domain.SessionNeedsMe: an open session with an agent that
	// holds a call or is parked.
	needsMeSQL = `(s.status NOT IN ('closed', 'archived') AND EXISTS (SELECT 1 FROM agent a INDEXED BY agent_session_idx WHERE a.session_id = s.id
		AND (a.status = 'parked' OR coalesce(json_array_length(a.projection, '$.held'), 0) > 0)))`
	// outcomeSQL is the outcome status a tally groups a session under
	// (domain.OutcomeOfSession).
	outcomeSQL = `CASE WHEN s.status IN ('closed', 'archived') THEN coalesce(json_extract(s.outcome, '$.status'), '') ELSE '' END`
)

// sessionWhere is the WHERE clauses of a filter: every field but Limit, and
// but States and After when the listing's aggregate (tally) is read.
func sessionWhere(f domain.SessionFilter, tally bool) []*sq {
	var out []*sq
	w := func(text string, args ...any) { out = append(out, (&sq{}).add(text, args...)) }
	if f.App != "" {
		w(`s.app = ?`, f.App)
	}
	switch f.Status {
	case "":
		w(`s.status <> 'archived'`)
	case domain.SessionStatusAll:
	default:
		w(`s.status = ?`, string(f.Status))
	}
	if f.ExternalID != "" {
		w(`s.external_id = ? AND s.external_id <> ''`, f.ExternalID) // session_external_id_idx's condition (externalIDTakenQuery)
	}
	if f.Partition != "" {
		w(`s.partition = ?`, f.Partition)
	}
	if f.OriginApp != "" || f.OriginPartition != "" {
		// session_origin_idx's condition, stated: an import's origin names a partition
		w(`s.origin_partition <> ''`)
		if f.OriginApp != "" {
			w(`s.origin_app = ?`, f.OriginApp)
		}
		if f.OriginPartition != "" {
			w(`s.origin_partition = ?`, f.OriginPartition)
		}
	}
	keys := make([]string, 0, len(f.Labels))
	for k := range f.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w(`EXISTS (SELECT 1 FROM json_each(s.labels) l WHERE l.key = ? AND l.value = ?)`, k, f.Labels[k])
	}
	if f.Participant != "" {
		// session_subject's key leads with the subject: the index
		w(`s.id IN (SELECT session_id FROM session_subject WHERE subject = ?)`, f.Participant)
	}
	if !f.ClosedBefore.IsZero() {
		w(`s.closed_at IS NOT NULL AND s.closed_at < ?`, ns(f.ClosedBefore))
	}
	if !f.ArchivedBefore.IsZero() {
		w(`s.archived_at IS NOT NULL AND s.archived_at < ?`, ns(f.ArchivedBefore))
	}
	if f.Kind != domain.SessionKindAny {
		// a replay is listed only when asked for (domain.SessionFilter.MatchesKind)
		w(`s.kind = ?`, string(f.Kind.OrLive()))
	}
	if f.Revision != 0 {
		w(`s.revision = ?`, f.Revision)
	}
	if f.Outcome != "" {
		w(`s.status IN ('closed', 'archived') AND json_extract(s.outcome, '$.status') = ?`, f.Outcome)
	}
	if f.Text != "" {
		// LIKE folds the ASCII letters and no others (SQLite's own rule, no
		// ICU), and the pattern is escaped: the text is a literal
		// (domain.SessionFilter.Text)
		lit := domain.LikeEscape(domain.FoldASCII(f.Text))
		w(`(s.id LIKE ? ESCAPE '\' OR s.external_id LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM json_each(s.labels) l WHERE l.value LIKE ? ESCAPE '\'))`,
			lit+"%", "%"+lit+"%", "%"+lit+"%")
	}
	if !f.CreatedFrom.IsZero() {
		w(`s.created_at >= ?`, ns(f.CreatedFrom))
	}
	if f.NeedsMe {
		w(needsMeSQL)
	}
	if tally {
		return out
	}
	if len(f.States) > 0 {
		q := (&sq{}).add(`(`+chipSQL+`) IN (`, ns(f.Now))
		for i, st := range f.States {
			if i > 0 {
				q.add(`, `)
			}
			q.add(`?`, st)
		}
		out = append(out, q.add(`)`))
	}
	if f.After != nil {
		// the keyset of the listing's order (domain.SessionFilter.After)
		w(`(s.created_at < ? OR (s.created_at = ? AND s.id < ?))`, ns(f.After.CreatedAt), ns(f.After.CreatedAt), f.After.ID)
	}
	return out
}

// statusIn is the positive set of statuses a status class reads, as an IN
// list of literals. The statuses are the domain's constants
// (domain.LiveSessionStatuses, EndedSessionStatuses), never input, so quoting
// them into the text is safe. A literal, not a bound value, is what lets the
// planner seek session_app_status_idx by what the statement says; a NOT IN
// could not be sought at all.
func statusIn(statuses []domain.SessionStatus) *sq {
	quoted := make([]string, len(statuses))
	for i, st := range statuses {
		quoted[i] = `'` + string(st) + `'`
	}
	return (&sq{}).add(`s.status IN (` + strings.Join(quoted, `, `) + `)`)
}

// whereSQL appends the clauses, joined by AND, to q.
func whereSQL(q *sq, clauses []*sq) {
	for i, c := range clauses {
		if i == 0 {
			q.add(` WHERE `)
		} else {
			q.add(` AND `)
		}
		q.add(c.String(), c.args...)
	}
}

// facetWhere is the clauses of the facets: the filter's App, Partition and
// Kind only (every status, the archived too).
func facetWhere(f domain.SessionFilter) []*sq {
	return sessionWhere(domain.SessionFilter{App: f.App, Partition: f.Partition, Kind: f.Kind, Status: domain.SessionStatusAll}, true)
}

// The listing's statements, each its text and arguments: what the store
// sends, and what the plan tests explain.

func findSQL(f domain.SessionFilter) (string, []any) {
	limit := f.Limit
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	q := (&sq{}).add(`SELECT ` + sessionReadCols + ` FROM session s`)
	whereSQL(q, sessionWhere(f, false))
	q.add(` ORDER BY s.created_at DESC, s.id DESC LIMIT ?`, limit)
	return q.String(), q.args
}

// tallySQL is one pass of the counts: the matches of one status class, live
// (the agents' probes a session, over the rows that are not closed or
// archived) or ended (closed and archived: their chip is their status and
// their outcome the session's own, so no agents join at all), grouped by chip,
// outcome and needs-me with their count and first creation. With tq.Step it
// also groups by bucket (the whole steps from tq.From, in nanoseconds; -1
// before tq.From, which is Older, not a bucket), so the counts and the strip
// are one pass and the groups are summed in Go.
func tallySQL(f domain.SessionFilter, tq domain.TallyQuery, live bool) (string, []any) {
	q := (&sq{})
	idxGroup := ``
	if tq.Step > 0 {
		idxGroup = `idx, `
	}
	q.add(`SELECT ` + idxGroup + `chip, outcome, needs, count(*), min(created_at) FROM (SELECT `)
	if tq.Step > 0 {
		from, step := ns(tq.From), int64(tq.Step)
		q.add(`CASE WHEN s.created_at >= ? THEN (s.created_at - ?) / ? ELSE -1 END AS idx, `, from, from, step)
	}
	var clauses []*sq
	if live {
		q.add(chipSQL+` AS chip, '' AS outcome, `+needsMeSQL+` AS needs, s.created_at AS created_at FROM session s`, ns(f.Now))
		clauses = append(sessionWhere(f, true), statusIn(domain.LiveSessionStatuses()))
	} else {
		nf := f
		nf.NeedsMe = false // an ended session needs nobody (domain.SessionNeedsMe)
		q.add(`s.status AS chip, coalesce(json_extract(s.outcome, '$.status'), '') AS outcome, 0 AS needs, s.created_at AS created_at FROM session s`)
		clauses = append(sessionWhere(nf, true), statusIn(domain.EndedSessionStatuses()))
	}
	whereSQL(q, clauses)
	q.add(`) GROUP BY ` + idxGroup + `chip, outcome, needs`)
	return q.String(), q.args
}

// oldestSQL is the oldest creation among the matches, no agents join.
func oldestSQL(f domain.SessionFilter) (string, []any) {
	q := (&sq{}).add(`SELECT min(s.created_at) FROM session s`)
	whereSQL(q, sessionWhere(f, true))
	return q.String(), q.args
}

// tallyPasses is the status classes read: the ended class is skipped for a
// needs-me filter (an ended session never needs me).
func tallyPasses(f domain.SessionFilter) []bool {
	if f.NeedsMe {
		return []bool{true}
	}
	return []bool{true, false}
}

// olderSQL counts the matches created before tq.From.
func olderSQL(f domain.SessionFilter, tq domain.TallyQuery) (string, []any) {
	q := (&sq{}).add(`SELECT count(*) FROM session s`)
	whereSQL(q, append(sessionWhere(f, true), (&sq{}).add(`s.created_at < ?`, ns(tq.From))))
	return q.String(), q.args
}

func revisionsSQL(f domain.SessionFilter) (string, []any) {
	q := (&sq{}).add(`SELECT s.revision, s.status, count(*) FROM session s`)
	whereSQL(q, sessionWhere(f, true))
	q.add(` GROUP BY s.revision, s.status`)
	return q.String(), q.args
}

// partitionsSQL reads the partitions in order, one entry a partition of the
// index (app, partition), at most one more than the facet holds.
func partitionsSQL(f domain.SessionFilter) (string, []any) {
	q := (&sq{}).add(`SELECT DISTINCT s.partition FROM session s`)
	whereSQL(q, append(facetWhere(f), (&sq{}).add(`s.partition <> ''`)))
	q.add(` ORDER BY s.partition LIMIT ?`, domain.MaxFacetPartitions+1)
	return q.String(), q.args
}

// placementsSQL counts the distinct placements of the facets' sessions: the
// placement is the column the table derives from the id (domain.PlacementOf's
// rule, PLACEMENT_OF in the schema), read from it as it is.
func placementsSQL(f domain.SessionFilter) (string, []any) {
	q := (&sq{}).add(`SELECT count(DISTINCT s.placement) FROM session s`)
	whereSQL(q, facetWhere(f))
	return q.String(), q.args
}

// sinceSQL is the oldest creation of the facets' sessions.
func sinceSQL(f domain.SessionFilter) (string, []any) {
	q := (&sq{}).add(`SELECT min(s.created_at) FROM session s`)
	whereSQL(q, facetWhere(f))
	return q.String(), q.args
}
