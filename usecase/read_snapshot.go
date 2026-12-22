package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ReadSnapshot is an operator's read of a session whole (the rows q names:
// its ledger, steps, outside rows, ...), live from the kernel's store or,
// once archived, from its archive file: what the quality module's run reads
// a replay with (check.SideOf), live or archived alike. Only a caller who
// reads the ledger whole (an operator, a service) reads it.
type ReadSnapshot struct {
	Coord    domain.Ledger
	Archives ArchiveReader // nil: an archived session is unavailable.archive
}

// Do reads the caller's session as q says (q.SessionID is the caller's).
func (u ReadSnapshot) Do(ctx context.Context, c domain.Caller, q domain.SnapshotQuery) (domain.SessionSnapshot, error) {
	s, err := callerSession(c)
	if err != nil {
		return domain.SessionSnapshot{}, err
	}
	if !c.ReadsLedger() {
		return domain.SessionSnapshot{}, c.Refuse("a session read whole is an operator's")
	}
	q.SessionIDs = []string{s.ID}
	return snapshotOf(ctx, u.Coord, u.Archives, q, func(s domain.Session) error { return c.Identity.StandsIn(s.Partition) })
}
