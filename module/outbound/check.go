package outbound

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// CheckRows implements module.SessionChecker: the cursors of sessions the
// kernel does not have (orphans), and what a removed session still has
// here (residue: its cursors and its log of attempts).
func (m *Module) CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	switch q.What {
	case domain.CheckRowsOrphans:
		return module.CheckOrphanSessions(ctx, h, q, Name, "outbound cursors", m.d.Store.SessionsAfter, func(ctx context.Context, session string) (module.OrphanInfo, error) {
			cursors, err := m.d.Store.Cursors(ctx, CursorQuery{Session: session})
			if err != nil || len(cursors) == 0 {
				return module.OrphanInfo{}, err
			}
			info := module.OrphanInfo{App: cursors[0].App}
			now := m.d.Clock.Now()
			for _, c := range cursors {
				if now.Sub(c.CreatedAt) < module.OrphanGrace {
					info.Young = true
				}
			}
			return info, nil
		})
	case domain.CheckRowsResidue:
		return module.CheckResidueSessions(ctx, q, Name, func(ctx context.Context, session string) (string, error) {
			cursors, err := m.d.Store.Cursors(ctx, CursorQuery{Session: session})
			if err != nil {
				return "", err
			}
			attempts, err := m.d.Store.Attempts(ctx, session, 1)
			if err != nil {
				return "", err
			}
			if len(cursors) == 0 && len(attempts) == 0 {
				return "", nil
			}
			return fmt.Sprintf("%d cursors and a log of attempts (%d shown)", len(cursors), len(attempts)), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
