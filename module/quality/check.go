package quality

import (
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// CheckRows implements module.SessionChecker: the follows of sessions the
// kernel does not have (orphans: the sweep reads the follow table by its
// primary key, the one table here whose rows lead with the session), and
// what a removed session still has here (residue: what SessionPurged takes
// of a live session, its follow, its matches, its grades as a live session
// and its probe runs). The cases cut from a session, and a replay's
// grades, stay by design (KeptAfterPurge) and are not residue. The residue
// check needs the app (the rows are the app's) and says it did not
// look when there is none.
func (m *Module) CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	switch q.What {
	case domain.CheckRowsOrphans:
		return module.CheckOrphanSessions(ctx, h, q, Name, "follows", m.d.Store.FollowSessionsAfter, func(ctx context.Context, session string) (module.OrphanInfo, error) {
			f, err := m.d.Store.GetFollow(ctx, session)
			if domain.HasCode(err, "not_found") {
				return module.OrphanInfo{}, nil
			}
			return module.OrphanInfo{App: f.App}, err
		})
	case domain.CheckRowsResidue:
		if q.Residue == nil || q.Residue.App == "" {
			return domain.CheckRowsPage{Skipped: []domain.CheckSkipped{{Reason: "quality: not checked, the answer names no app"}}}, nil
		}
		app := q.Residue.App
		return module.CheckResidueSessions(ctx, q, Name, func(ctx context.Context, session string) (string, error) {
			var left []string
			if _, err := m.d.Store.GetFollow(ctx, session); err == nil {
				left = append(left, "its follow")
			} else if !domain.HasCode(err, "not_found") {
				return "", err
			}
			matches, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Session: session, Limit: 1})
			if err != nil {
				return "", err
			}
			if len(matches) > 0 {
				left = append(left, "its matches")
			}
			live, err := m.d.Store.HasLiveGrade(ctx, app, session)
			if err != nil {
				return "", err
			}
			if live {
				left = append(left, "its grades as a live session")
			}
			probes, err := m.d.Store.ListProbeRunsOfSession(ctx, app, session)
			if err != nil {
				return "", err
			}
			if len(probes) > 0 {
				left = append(left, fmt.Sprintf("%d probe runs", len(probes)))
			}
			return strings.Join(left, ", "), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
