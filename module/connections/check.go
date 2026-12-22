package connections

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// CheckRows implements module.SessionChecker: the flows in progress and the
// held calls of sessions the kernel does not have (orphans: the flows are
// read first, then the calls, by the indexes on their session columns; the
// cursor is "state:<session>" or "wait:<session>"), and what a removed
// session still has here (residue: what SessionPurged takes, its flows and
// its held calls). The statuses are the holders', not a session's, and are
// no part of this check.
func (m *Module) CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	switch q.What {
	case domain.CheckRowsOrphans:
		// read counts the rows the call touched: the index entries of the
		// sessions the sweep returned and the rows of each orphan's follow-up
		// read, as the budget counts them.
		read := 0
		source := func(tag, what string) module.SessionSource {
			return module.SessionSource{Tag: tag, What: what, Page: func(ctx context.Context, after string, n int) ([]string, error) {
				counts, err := m.d.Store.SessionsAfter(ctx, tag, after, n)
				ids := make([]string, 0, len(counts))
				for _, c := range counts {
					ids = append(ids, c.Session)
					read += c.Rows
				}
				return ids, err
			}}
		}
		page, err := module.CheckOrphanSources(ctx, h, q, Name, []module.SessionSource{source(StateSessions, "flows in progress"), source(WaitSessions, "held calls")}, func(ctx context.Context, session string) (module.OrphanInfo, error) {
			rows, err := m.d.Store.SessionRows(ctx, session)
			read += len(rows)
			if err != nil || len(rows) == 0 {
				return module.OrphanInfo{}, err
			}
			info := module.OrphanInfo{App: rows[0].App}
			now := m.d.Clock.Now()
			for _, r := range rows {
				if now.Sub(r.CreatedAt) < module.OrphanGrace {
					info.Young = true
				}
			}
			return info, nil
		})
		if err == nil {
			page.Read = read
		}
		return page, err
	case domain.CheckRowsResidue:
		return module.CheckResidueSessions(ctx, q, Name, func(ctx context.Context, session string) (string, error) {
			rows, err := m.d.Store.SessionRows(ctx, session)
			if err != nil || len(rows) == 0 {
				return "", err
			}
			return fmt.Sprintf("%d flows or held calls", len(rows)), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
