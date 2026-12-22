package usecase

import (
	"context"
	"slices"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// FindSessions lists sessions by app, status, partition and labels, newest
// first. Without Mine it is an operator's view: the edge admits it by
// coarse scope, and there is no per-session grant to check. With Mine it is
// the caller's own list ("my sessions"): only the sessions where the
// caller's subject is a present participant, which any signed-in caller
// may ask for.
type FindSessions struct {
	Coord domain.Sessions
}

// FindSessionsQuery is a filter, and whether it is the caller's own list.
type FindSessionsQuery struct {
	domain.SessionFilter
	// Mine keeps only the sessions where the caller (domain.IdentityFrom)
	// is a present participant (domain.PresentParticipant): the store's
	// SessionFilter.Participant, resolved from the caller, never named.
	// An anonymous caller has no list of its own (auth.unauthenticated).
	Mine bool
	// ID keeps the one session of that id, when the rest of the filter
	// keeps it: a lookup of a session by its id alone (the CLI's, to learn
	// the app a session command's path names). An empty Status keeps it
	// whatever its status, archived included, since the id names it; the
	// partition claim and Mine hold as for any listing. None found is an
	// empty listing, never not_found.
	ID string
}

// Do runs the filter (an operator's listing).
func (u FindSessions) Do(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	return u.Find(ctx, FindSessionsQuery{SessionFilter: f})
}

// ListedSession is one row of a listing as the caller reads it: the
// session through the caller's read filter (domain.ReadFilter.Session: a
// participant who does not read the ledger gets no params, grants or
// spend), without params (a listing carries none), and whether the caller
// reads its spend (an operator's listing; on the caller's own, a ledger
// reader of that session: domain.Caller.ReadsLedger), so no consumer
// judges it again. A nil meter is not "no spend": Spend says it.
type ListedSession struct {
	Session domain.Session
	Spend   bool
	// caller is the caller judged against the row as stored (its grants
	// and params, which Session no longer carries): what ParkedRoots
	// reads the session as.
	caller domain.Caller
}

// Find runs the query: the sessions as the caller reads them (an operator
// reads them as stored; Mine reads each through the caller's read filter).
func (u FindSessions) Find(ctx context.Context, q FindSessionsQuery) ([]domain.Session, error) {
	rows, err := u.find(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Session, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Session)
	}
	return out, nil
}

// List runs the query as a listing: Find's rows without params, each with
// its spend verdict.
func (u FindSessions) List(ctx context.Context, q FindSessionsQuery) ([]ListedSession, error) {
	rows, err := u.find(ctx, q)
	for i := range rows {
		rows[i].Session.Params = nil
	}
	return rows, err
}

func (u FindSessions) find(ctx context.Context, q FindSessionsQuery) ([]ListedSession, error) {
	f := q.SessionFilter
	if f.Status != "" {
		switch f.Status {
		case domain.SessionRunning, domain.SessionClosing, domain.SessionClosed, domain.SessionArchived:
		default:
			return nil, domain.Invalid("unknown session status", domain.FieldDetail("status", "enum", string(f.Status)+" (running|closing|closed|archived)"))
		}
	}
	if f.Partition != "" && !domain.ValidPartition(f.Partition) {
		return nil, domain.Invalid("malformed partition", domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
	}
	if f.Limit < 0 || f.Limit > 1000 {
		return nil, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0..1000"))
	}
	id := domain.IdentityFrom(ctx)
	// The partition claim (domain.Identity.StandsIn): a bound caller's
	// listing is its partition's, operator or not; naming another is
	// refused.
	if id.Partition != "" {
		if f.Partition != "" {
			if err := id.StandsIn(f.Partition); err != nil {
				return nil, err
			}
		}
		f.Partition = id.Partition
	}
	// The audience claim (domain.Identity.InApp): an identity whose token
	// names apps lists those apps' sessions only; naming another is
	// refused. It narrows every listing, though only the caller's own
	// reaches an outside identity (the operator's listing is refused it at
	// the edge).
	var apps []string
	if f.App != "" {
		if err := id.InApp(f.App); err != nil {
			return nil, err
		}
	} else if id.Issuer != "" || id.Apps != nil {
		apps = id.Apps
		if apps == nil {
			apps = []string{} // an outside token for no app stands at none
		}
	}
	if q.Mine {
		if id.IsAnonymous() || id.Subject == "" {
			return nil, id.Refusal(false, "listing your own sessions needs a signed-in caller")
		}
		// the store's subject index answers it (SessionFilter.Participant):
		// every session of the caller's, however old
		f.Participant = id.Subject
	}
	var sessions []domain.Session
	var err error
	switch {
	case q.ID != "":
		sessions, err = u.byID(ctx, q.ID, f)
		if apps != nil {
			sessions = slices.DeleteFunc(sessions, func(s domain.Session) bool { return !slices.Contains(apps, s.App) })
		}
	case apps != nil:
		sessions, err = u.inApps(ctx, apps, f)
	default:
		sessions, err = u.Coord.FindSessions(ctx, f)
	}
	if err != nil {
		return nil, err
	}
	out := make([]ListedSession, 0, len(sessions))
	for _, s := range sessions {
		c := domain.SessionCaller(id, s)
		r := ListedSession{Session: s, Spend: true, caller: c}
		if q.Mine {
			// the operator's listing is admitted by coarse scope; the
			// caller's own reads each row as its other reads do
			r.Session, r.Spend = c.ReadFilter(nil).Session(s), c.ReadsLedger()
		}
		out = append(out, r)
	}
	return out, nil
}

// inApps is the listing of filter f within apps: each app's page, merged
// newest first (then by id, descending, the listing's order) and cut to the
// limit, so a page continues from its cursor across them. No apps lists
// nothing.
func (u FindSessions) inApps(ctx context.Context, apps []string, f domain.SessionFilter) ([]domain.Session, error) {
	out := []domain.Session{}
	for _, app := range apps {
		one := f
		one.App = app
		got, err := u.Coord.FindSessions(ctx, one)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	if len(apps) == 1 {
		return out, nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	limit := f.Limit
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// byID is the listing of the one session id names, kept when the filter
// keeps it (FindSessionsQuery.ID).
func (u FindSessions) byID(ctx context.Context, id string, f domain.SessionFilter) ([]domain.Session, error) {
	s, err := u.Coord.GetSession(ctx, id)
	if domain.HasCode(err, "not_found.session") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if f.Status == "" {
		f.Status = s.Status
	}
	keep := (f.App == "" || s.App == f.App) && (f.ExternalID == "" || s.ExternalID == f.ExternalID) &&
		(f.Partition == "" || s.Partition == f.Partition) && f.MatchesStatus(s) && f.MatchesKind(s) && f.MatchesAfter(s)
	if _, ok := domain.PresentParticipant(s, f.Participant); f.Participant != "" && !ok {
		keep = false
	}
	for k, v := range f.Labels {
		keep = keep && s.Labels[k] == v
	}
	if !keep {
		return nil, nil
	}
	return []domain.Session{s}, nil
}
