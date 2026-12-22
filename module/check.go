package module

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// SessionChecker is a module that checks the rows it keeps for sessions
// against the kernel (the consistency checker,
// docs/2026-12-16-design-consistency-checker.md). It reads and reports; it
// changes nothing. A call is bounded by q.Budget rows and resumes at the
// cursor it hands back. The kernel's facts come through the CheckHost,
// since a module imports domain and module alone.
//
// A module with a store of sessions' rows answers CheckRowsOrphans (the
// rows of sessions the kernel does not have) and CheckRowsResidue (what
// each of the sessions q.Residue names, which an erase or a purge said it
// removed, still has) with CheckOrphanSessions and CheckResidueSessions.
type SessionChecker interface {
	CheckRows(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error)
}

// OrphanInfo is what a module knows of an orphan row beyond its session id:
// the app it names, and whether it is young (younger than OrphanGrace: the
// module writes before the kernel does when a session opens, and a sweep may
// read between the two).
type OrphanInfo struct {
	App   string
	Young bool
}

// OrphanGrace is how long a row may stand without a kernel session before
// the sweep calls it an error: the stale check's own hour.
const OrphanGrace = time.Hour

// OrphanInspector reads the module's row of an orphan session for its
// OrphanInfo. It is asked of the orphans alone.
type OrphanInspector func(ctx context.Context, session string) (OrphanInfo, error)

// CheckOrphanSessions is the orphan sweep of a module whose table names a
// session: page reads up to n distinct session ids past a cursor, in the
// order the cursor compares them (an index on the session column). Each one
// the kernel has no row for is a finding, asked twice before it is believed
// (the sweep reads the module's table and the kernel's rows at two
// instants). what names the rows for the operator ("outbound cursors").
//
// A session that still owes a lifecycle call is not an orphan: a purge or an
// open that is mid-way leaves rows its retry clears, and the stale check
// judges the retry. An orphan the inspector (nil: none) calls young is a
// warning, not an error, and the finding carries the app the row names.
func CheckOrphanSessions(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery, module, what string, page func(ctx context.Context, after string, n int) ([]string, error), inspect OrphanInspector) (domain.CheckRowsPage, error) {
	if q.Budget <= 0 {
		return domain.CheckRowsPage{}, domain.Invalid("a check reads at least one row", domain.FieldDetail("budget", "range", "more than 0"))
	}
	ids, err := page(ctx, q.After, q.Budget)
	if err != nil {
		return domain.CheckRowsPage{}, err
	}
	out := domain.CheckRowsPage{Read: len(ids)}
	for _, id := range ids {
		exists := false
		for range 2 {
			if exists, err = h.SessionExists(ctx, id); err != nil {
				return domain.CheckRowsPage{}, err
			}
			if exists {
				break
			}
		}
		if exists {
			continue
		}
		owed, err := h.OwesLifecycleCalls(ctx, id)
		if err != nil {
			return domain.CheckRowsPage{}, err
		}
		if owed {
			continue
		}
		f := domain.CheckFinding{Check: domain.CheckOrphan, Severity: domain.CheckSeverityError, Session: id,
			What: module + ".orphan", Detail: fmt.Sprintf("module %s keeps %s of session %s, which the kernel does not have", module, what, id)}
		if inspect != nil {
			info, err := inspect(ctx, id)
			if err != nil {
				return domain.CheckRowsPage{}, err
			}
			f.App = info.App
			if info.Young {
				f.Severity = domain.CheckSeverityWarn
				f.Detail += " (younger than an hour: a session may be opening)"
			}
		}
		out.Findings = append(out.Findings, f)
	}
	if len(ids) >= q.Budget {
		out.Next = ids[len(ids)-1]
	}
	return out, nil
}

// CheckResidueSessions is the residue check of a module: for each session
// q.Residue names, left says what the module still keeps of it ("" for
// nothing). It reads only.
func CheckResidueSessions(ctx context.Context, q domain.CheckRowsQuery, module string, left func(ctx context.Context, session string) (string, error)) (domain.CheckRowsPage, error) {
	if q.Residue == nil {
		return domain.CheckRowsPage{}, domain.Invalid("a residue check names the sessions", domain.FieldDetail("residue", "required", "the answer's sessions"))
	}
	out := domain.CheckRowsPage{}
	for _, id := range q.Residue.Sessions {
		out.Read++
		what, err := left(ctx, id)
		if err != nil {
			return domain.CheckRowsPage{}, err
		}
		if what != "" {
			out.Findings = append(out.Findings, domain.CheckFinding{Check: domain.CheckResidue, Severity: domain.CheckSeverityError, App: q.Residue.App,
				Partition: q.Residue.Partition, Session: id, What: module + ".residue", Detail: fmt.Sprintf("module %s still keeps %s of the removed session %s", module, what, id)})
		}
	}
	return out, nil
}

// SessionSource is one table of a module that keeps rows of sessions in
// more than one: its tag (in the cursor), what its rows are called, and its
// read of the distinct session ids past a cursor.
type SessionSource struct {
	Tag  string
	What string
	Page func(ctx context.Context, after string, n int) ([]string, error)
}

// CheckOrphanSources is the orphan sweep of a module whose rows of sessions
// are in several tables: CheckOrphanSessions over each source in order. The
// cursor it hands back is "<tag>:<session>" (a cursor that is not one the
// sweep gave is req.invalid.params, field after); a source that ends starts
// the next at "<next tag>:", and the last ends the sweep.
func CheckOrphanSources(ctx context.Context, h domain.CheckHost, q domain.CheckRowsQuery, module string, sources []SessionSource, inspect OrphanInspector) (domain.CheckRowsPage, error) {
	if len(sources) == 0 {
		return domain.CheckRowsPage{}, nil
	}
	i, after := 0, ""
	if q.After != "" {
		tag, rest, ok := strings.Cut(q.After, ":")
		i = slices.IndexFunc(sources, func(s SessionSource) bool { return s.Tag == tag })
		if !ok || i < 0 {
			return domain.CheckRowsPage{}, domain.Invalid("the "+module+" cursor is not one it gave", domain.FieldDetail("after", "invalid", "a cursor an earlier answer gave"))
		}
		after = rest
	}
	q.After = after
	src := sources[i]
	page, err := CheckOrphanSessions(ctx, h, q, module, src.What, src.Page, inspect)
	if err != nil {
		return page, err
	}
	switch {
	case page.Next != "":
		page.Next = src.Tag + ":" + page.Next
	case i+1 < len(sources):
		page.Next = sources[i+1].Tag + ":" // this table is done: the next comes
	}
	return page, nil
}
