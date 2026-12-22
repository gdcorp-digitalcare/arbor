package memory

import (
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// cursorSep separates the app from the session in the sweep's cursor.
const cursorSep = "\x1f"

// CheckRows implements module.SessionChecker: the notes of sessions the
// kernel does not have (orphans: the sweep reads the (app, session) pairs in
// order by the index on them; its cursor is "<app>\x1f<session>"), and what
// a removed session still has here (residue: its notes, their history and
// the calls made from it, which SessionDeleted removes; the rows are the
// app's, so the check says it did not look when the answer names none).
// The partition and app notes are no session's and are not read here.
func (m *Module) CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	switch q.What {
	case domain.CheckRowsOrphans:
		var after SessionKey
		if q.After != "" {
			app, session, ok := strings.Cut(q.After, cursorSep)
			if !ok {
				return domain.CheckRowsPage{}, domain.Invalid("the memory cursor is not one it gave", domain.FieldDetail("after", "invalid", "a cursor an earlier answer gave"))
			}
			after = SessionKey{App: app, Session: session}
		}
		apps := map[string]string{}
		var last SessionKey
		// read counts the rows the call touched: the index entries of the
		// sessions the sweep returned (their notes) and the rows of each
		// orphan's follow-up read, as the budget counts them.
		read := 0
		page, err := module.CheckOrphanSessions(ctx, h, q, Name, "notes", func(ctx context.Context, _ string, n int) ([]string, error) {
			keys, err := m.store.SessionsAfter(ctx, after, n)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(keys))
			for _, k := range keys {
				apps[k.Session] = k.App
				read += k.Rows
				ids = append(ids, k.Session)
				last = k
			}
			return ids, nil
		}, func(ctx context.Context, session string) (module.OrphanInfo, error) {
			app := apps[session]
			rows, err := m.store.SessionRows(ctx, app, session)
			if err != nil {
				return module.OrphanInfo{}, err
			}
			read += rows.Notes + rows.Revisions + rows.Calls
			return module.OrphanInfo{App: app, Young: !rows.Newest.IsZero() && m.clock.Now().Sub(rows.Newest) < module.OrphanGrace}, nil
		})
		if err == nil {
			page.Read = read
			if page.Next != "" {
				page.Next = last.App + cursorSep + last.Session
			}
		}
		return page, err
	case domain.CheckRowsResidue:
		if q.Residue == nil || q.Residue.App == "" {
			return domain.CheckRowsPage{Skipped: []domain.CheckSkipped{{Reason: "memory: not checked, the answer names no app"}}}, nil
		}
		app := q.Residue.App
		return module.CheckResidueSessions(ctx, q, Name, func(ctx context.Context, session string) (string, error) {
			rows, err := m.store.SessionRows(ctx, app, session)
			if err != nil || rows == (SessionRows{}) {
				return "", err
			}
			return fmt.Sprintf("%d notes, %d revisions and %d calls", rows.Notes, rows.Revisions, rows.Calls), nil
		})
	}
	return domain.CheckRowsPage{}, domain.Invalid("no such check "+q.What, domain.FieldDetail("what", "invalid", "orphans or residue"))
}
