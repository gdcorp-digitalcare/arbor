package domain

import (
	"cmp"
	"encoding/json"
	"slices"
	"sort"
	"time"
)

// LifecycleCall is one lifecycle call the kernel owes a resource module
// (docs/2026-10-04-design-resource.md §1 "To the kernel"): the transactional outbox
// of the kernel's delivery to modules, with the guarantee a binding gives
// an outbox entry (at least once). The store writes one per module the
// session's app uses (the pinned definition's Uses), in the same
// transaction as the lifecycle change that owes it:
//
//   - ModuleSessionClosed, by the write that closes the session (a commit,
//     a kill, a terminate or a sweep that ends its last actor);
//   - ModuleSessionForked, by ForkSession, on the fork;
//   - ModuleSessionImported, by ImportSession, on the imported session;
//   - ModuleSessionDeleted, by ArchiveSession (the session's rows leave the
//     kernel's tables, so the modules' rows for it go too) and by
//     DeleteSession (a purge).
//
// A row carries what the call needs without the session's other rows, so
// a call owed for a purged session is still made. The node's module host
// makes the owed calls right after the change and on every sweep, and
// acknowledges each (Sessions.AckLifecycleCall) only once the module
// returned no error: a node that dies between the change and the call, or
// before its ack, leaves the row for the next sweep, and the module hears
// the call again (every lifecycle call is idempotent).
//
// ModuleSessionPurged is owed by DeleteSession alone, one row with Module
// "" (the node tells every module that implements module.SessionPurger,
// whatever the session's app declares); it neither supersedes nor is
// superseded.
//
// A ModuleSessionDeleted row supersedes every other row owed for its
// session (the successor's open and the purge's excepted): writing one removes them (a close or a fork made after the
// module removed the session's rows would bring them back). So a session
// has at most one owed row per (module, call).
type LifecycleCall struct {
	// ID is the store's, increasing in the order the calls were owed (the
	// list's order, oldest first); an id is never reused.
	ID int64
	// Session is the session the call is about (for a fork, the fork), as
	// it was: its app, partition and revision.
	Session   string
	App       string
	Partition string
	Revision  int
	Module    string
	Call      string // ModuleSessionClosed | ModuleSessionForked | ModuleSessionImported | ModuleSessionDeleted | KernelSessionSuccessor (Module "")
	// From and At are a fork's origin and the ledger position it was forked
	// at, and Actors how the fork renamed the actors it copied (origin id →
	// fork id); empty for every other call.
	From   string
	At     int64
	Actors map[string]string
	// AsOf is the time of the origin's ledger entry at At
	// (ForkOrigin.AsOf): a module copies what it held then. Zero for every
	// other call, and for a fork that named none.
	AsOf time.Time
	// Successor is a KernelSessionSuccessor row's request (SuccessorSpec,
	// as the outcome named it); nil for every other call.
	Successor json.RawMessage
	// Export is a ModuleSessionImported row's module export (what the
	// module wrote into the archive the session was imported from), with
	// From and At the archive's origin and head and Actors how the import
	// renamed the actors; nil for every other call.
	Export json.RawMessage
	// AttemptedAt is the call's last failed attempt (DeferLifecycleCall);
	// nil for a call never attempted. The owed list orders by it.
	AttemptedAt *time.Time
}

// PurgedCallOf is the one row a purge owes besides its deleted rows: the
// purge-only call (ModuleSessionPurged), Module "" because every module of
// the node that implements module.SessionPurger hears it, whatever the
// session's app uses. Every store writes it in DeleteSession's transaction,
// after the deleted rows, for a session whose app uses no module too.
func PurgedCallOf(s Session) LifecycleCall {
	return LifecycleCall{Session: s.ID, App: s.App, Partition: s.Partition, Revision: s.Revision, Call: ModuleSessionPurged}
}

// LifecycleCallsOf is the calls a lifecycle change owes for session s: one
// per module its app uses (ParamsOf(s).Uses), by module name, in name
// order, without ids. For ModuleSessionForked, s is the fork (its
// ForkedFrom says the origin and the position) and actors how it renamed
// the actors it copied. A session whose app uses no module owes nothing.
// Every store writes these rows: the memory and SQLite stores from this
// function, the Postgres store in its procedures by the same rule.
func LifecycleCallsOf(s Session, call string, actors map[string]string) []LifecycleCall {
	uses := ParamsOf(s).Uses
	if len(uses) == 0 {
		return nil
	}
	names := make([]string, 0, len(uses))
	for n := range uses {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]LifecycleCall, 0, len(names))
	for _, n := range names {
		c := LifecycleCall{Session: s.ID, App: s.App, Partition: s.Partition, Revision: s.Revision, Module: n, Call: call}
		if call == ModuleSessionForked || call == ModuleSessionImported {
			c.Actors = CloneActorMap(actors)
		}
		if call == ModuleSessionForked {
			if s.ForkedFrom != nil {
				c.From, c.At, c.AsOf = s.ForkedFrom.Session, s.ForkedFrom.At, s.ForkedFrom.AsOf
			}
		}
		out = append(out, c)
	}
	return out
}

// CloneActorMap is a copy of a fork's actor renames, never nil.
func CloneActorMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ForkRenames is how a fork renamed the actors it copied (origin id →
// fork id): cmd.AgentIDs narrowed to the fork's agents (an extra entry,
// which ForkCmd allows, names no copied actor).
func ForkRenames(cmd ForkCmd, forkAgents []Agent) map[string]string {
	copied := make(map[string]bool, len(forkAgents))
	for _, a := range forkAgents {
		copied[a.ID] = true
	}
	out := map[string]string{}
	for old, n := range cmd.AgentIDs {
		if copied[n] {
			out[old] = n
		}
	}
	return out
}

// OwedOrder is calls in the order the owed list gives them
// (Sessions.OwedLifecycleCalls): never attempted first, by id, then by the
// last attempt, oldest first, then by id. calls is not changed.
func OwedOrder(calls []LifecycleCall) []LifecycleCall {
	out := slices.Clone(calls)
	slices.SortStableFunc(out, func(a, b LifecycleCall) int {
		switch {
		case a.AttemptedAt == nil && b.AttemptedAt != nil:
			return -1
		case a.AttemptedAt != nil && b.AttemptedAt == nil:
			return 1
		case a.AttemptedAt != nil && !a.AttemptedAt.Equal(*b.AttemptedAt):
			return a.AttemptedAt.Compare(*b.AttemptedAt)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}
