package artifacts

import (
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// cursorSep separates the app from the scope in the sweep's cursor.
const cursorSep = "\x1f"

// CheckRows implements module.SessionChecker: the instances of sessions the
// kernel does not have (orphans: the sweep reads the (app, scope) pairs of
// the session scopes in order by the index on them, and takes each
// session once, the scopes under it (an agent's, a group's) with it; its
// cursor is "<app>\x1f<scope>"), and what a removed session still has here
// (residue: the versions in the session's tree, which SessionDeleted
// removes; the rows are the app's, so the check says it did not look when
// the answer names none). The app's and the partitions' instances are no
// session's and are not read here.
func (m *Module) CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	switch q.What {
	case domain.CheckRowsOrphans:
		var after ScopeKey
		if q.After != "" {
			app, scope, ok := strings.Cut(q.After, cursorSep)
			if !ok {
				return domain.CheckRowsPage{}, domain.Invalid("the artifacts cursor is not one it gave", domain.FieldDetail("after", "invalid", "a cursor an earlier answer gave"))
			}
			after = ScopeKey{App: app, Scope: scope}
		}
		// The session the cursor stands at was judged by the call before: its
		// other scopes, which follow, are not judged again. A session's scopes
		// are contiguous in the order the sweep reads only when no session's id
		// is another's prefix followed by a byte below '/' ("s1" and "s1-2": the
		// scopes sort s1, s1-2, s1/agent:x); ids are "<placement>.<uuid>", of one
		// length past the placement, so no id is another's prefix.
		judged := ScopeSession(after.Scope)
		apps := map[string]string{}
		var last ScopeKey
		// read counts the rows the call touched: the index entries of every scope
		// the sweep fetched (a skipped scope of a judged session too) and the
		// rows of each orphan's follow-up read, as the budget counts them.
		read := 0
		page, err := module.CheckOrphanSessions(ctx, h, q, Name, "instances", func(ctx context.Context, _ string, n int) ([]string, error) {
			var ids []string
			for len(ids) < n {
				keys, err := m.store.SessionScopesAfter(ctx, after, n)
				if err != nil {
					return nil, err
				}
				for _, k := range keys {
					read += k.Rows // every one fetched counts, the ones past the page's end too
				}
				for _, k := range keys {
					after = k
					if s := ScopeSession(k.Scope); s != "" && s != judged {
						judged = s
						apps[s] = k.App
						ids = append(ids, s)
						last = k
						if len(ids) == n {
							break
						}
					}
				}
				if len(keys) < n {
					break
				}
			}
			return ids, nil
		}, func(ctx context.Context, session string) (module.OrphanInfo, error) {
			app := apps[session]
			rows, err := m.store.SessionRows(ctx, app, session)
			if err != nil {
				return module.OrphanInfo{}, err
			}
			read += rows.Versions
			return module.OrphanInfo{App: app, Young: !rows.Newest.IsZero() && m.clock.Now().Sub(rows.Newest) < module.OrphanGrace}, nil
		})
		if err == nil {
			page.Read = read
			if page.Next != "" {
				page.Next = last.App + cursorSep + last.Scope
			}
		}
		return page, err
	case domain.CheckRowsResidue:
		if q.Residue == nil || q.Residue.App == "" {
			return domain.CheckRowsPage{Skipped: []domain.CheckSkipped{{Reason: "artifacts: not checked, the answer names no app"}}}, nil
		}
		app := q.Residue.App
		return module.CheckResidueSessions(ctx, q, Name, func(ctx context.Context, session string) (string, error) {
			rows, err := m.store.SessionRows(ctx, app, session)
			if err != nil || rows.Versions == 0 {
				return "", err
			}
			return fmt.Sprintf("%d versions", rows.Versions), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
