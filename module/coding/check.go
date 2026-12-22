package coding

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// CheckRows implements module.SessionChecker: the rows the module keeps of
// sessions the kernel does not have (orphans: the workspaces' rows, then the
// approvals, then the held waits, each read by an index that leads with the
// session; the cursor is "workspace:<session>", "approval:<session>" or
// "wait:<session>"), and what a removed session still has here (residue:
// the rows SessionDeleted takes). It reads the store and nothing on disk: a
// work tree a purge left is the start's sweep's (sweepTrees), which finds
// it by its actor file.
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
		sources := []module.SessionSource{
			source(WorkspaceSessions, "workspaces"), source(ApprovalSessions, "approvals"), source(WaitSessions, "held waits"),
		}
		page, err := module.CheckOrphanSources(ctx, h, q, Name, sources, func(ctx context.Context, session string) (module.OrphanInfo, error) {
			rows, err := m.d.Store.SessionRows(ctx, session)
			if err != nil {
				return module.OrphanInfo{}, err
			}
			read += len(rows)
			var info module.OrphanInfo
			now := m.d.Clock.Now()
			for _, r := range rows {
				if info.App == "" {
					info.App = r.App
				}
				if !r.At.IsZero() && now.Sub(r.At) < module.OrphanGrace {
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
			if err != nil {
				return "", err
			}
			if len(rows) == 0 {
				// no row: the purge record a purge keeps owed past its
				// bound (the prune after the grace has not completed it)
				return m.purgeLeft(session)
			}
			return fmt.Sprintf("%d workspace, approval or held wait rows", len(rows)), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
