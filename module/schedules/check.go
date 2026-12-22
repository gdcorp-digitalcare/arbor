package schedules

import (
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// CheckRows implements module.SessionChecker: the sessions the firing log
// and the runs' last firing name that the kernel does not have (a purge
// clears them: ClearSession), and what still names a removed session. The
// orphan sweep reads the firings first, then the runs; its cursor is
// "f:<session>" or "r:<session>".
func (m *Module) CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	switch q.What {
	case domain.CheckRowsOrphans:
		source, after := FiringSessions, ""
		if q.After != "" {
			tag, rest, ok := strings.Cut(q.After, ":")
			if !ok || (tag != "f" && tag != "r") {
				return domain.CheckRowsPage{}, domain.Invalid("the schedules cursor is not one it gave", domain.FieldDetail("after", "invalid", "a cursor an earlier answer gave"))
			}
			if tag == "r" {
				source = RunSessions
			}
			after = rest
		}
		q.After = after
		what := "firings"
		if source == RunSessions {
			what = "last firings"
		}
		page, err := module.CheckOrphanSessions(ctx, h, q, Name, "schedule "+what, func(ctx context.Context, after string, n int) ([]string, error) {
			return m.d.Store.SessionsAfter(ctx, source, after, n)
		}, nil)
		if err != nil {
			return page, err
		}
		tag := "f"
		if source == RunSessions {
			tag = "r"
		}
		switch {
		case page.Next != "":
			page.Next = tag + ":" + page.Next
		case source == FiringSessions:
			page.Next = "r:" // the firings are done: the runs come next
		}
		return page, nil
	case domain.CheckRowsResidue:
		return module.CheckResidueSessions(ctx, q, Name, func(ctx context.Context, session string) (string, error) {
			n, err := m.d.Store.SessionRows(ctx, session)
			if err != nil || n == 0 {
				return "", err
			}
			return fmt.Sprintf("%d firing or run rows that name it", n), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
