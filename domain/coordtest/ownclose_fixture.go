package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An actor's own close ends its subtree (docs/model.md §2.8), so the
// interface can no longer leave a live actor under a closing or closed
// one. An import still can: it validates the shape of what it is given and
// nothing more. importForest builds such a forest: the forest already made
// in session src (every actor live, as the ordinary calls make them) is
// archived, the named actors are marked closing (a terminate to itself, as
// a close writes) or closed (with its close event delivered to its
// parent), and the archive is imported as a new session. The scenarios
// that hold the stores' walks through a closing or closed actor stay a
// defence for imported state, on this fixture.

// importedForest is the session an import made and where each named actor
// of src went.
type importedForest struct {
	forest forest
	ids    map[string]string // the source actor's id to the imported one
}

// archiveOf is session sessionID as its archive holds it, read at its
// head (the same as archiveFrom, on the steps group's store).
func archiveOfSteps(t *testing.T, s StepsStore, sessionID string) domain.Archive {
	t.Helper()
	ctx := context.Background()
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sessionID}, Ledger: true, Outside: true, Bindings: true})
	require.NoError(t, err)
	a := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := s.ActorLedger(ctx, sessionID, ag.ID, 0, 0, false)
		require.NoError(t, err)
		a.Index = append(a.Index, domain.IndexRowsOf(ag.ID, own)...)
	}
	return a
}

// importForest imports session src with the actors closing marked closing
// and the actors closed marked closed (a closed actor's close reaches its
// parent as a child_event, as a close does), at time at. The returned
// forest is the imported session with its two roots; ids maps every
// source actor.
func importForest(t *testing.T, s StepsStore, src forest, closing, closed []string, at time.Time) importedForest {
	t.Helper()
	ctx := context.Background()
	a := archiveOfSteps(t, s, src.session.ID)
	byID := map[string]int{}
	for i, ag := range a.Actors {
		byID[ag.ID] = i
	}
	pos := a.Head
	next := func() int64 { pos++; return pos }
	for _, id := range closing {
		i, ok := byID[id]
		require.True(t, ok, "%s is an actor of the source session", id)
		a.Actors[i].Status = domain.AgentClosing
		p := next()
		a.Entries = append(a.Entries, domain.LedgerEntry{Pos: p, Entry: "message", Kind: string(domain.KindTerminate), FromAgent: id, ToAgent: id,
			Seq: p, Payload: raw(`{"reason":"terminated"}`), At: at})
	}
	for _, id := range closed {
		i, ok := byID[id]
		require.True(t, ok, "%s is an actor of the source session", id)
		ag := &a.Actors[i]
		ag.Status = domain.AgentClosed
		p := next()
		ag.ClosedPos = p
		closedAt := at
		ag.ClosedAt = &closedAt
		a.Entries = append(a.Entries, domain.LedgerEntry{Pos: p, Entry: domain.EntryEvent, Kind: string(domain.KindChildEvent), FromAgent: id, Epoch: ag.Epoch,
			Payload: domain.ChildEventPayload(*ag, domain.ChildEvent{Event: domain.ChildEventClosed}), At: at})
		if ag.ParentID != "" {
			m := next()
			a.Entries = append(a.Entries, domain.LedgerEntry{Pos: m, Entry: "message", Kind: string(domain.KindChildEvent), FromAgent: id, ToAgent: ag.ParentID,
				Seq: m, Payload: domain.ChildEventPayload(*ag, domain.ChildEvent{Event: domain.ChildEventClosed}), At: at})
		}
	}
	a.Head = pos
	cmd := importCmd(a)
	// the import lives beside its source: the ids a scenario then mints for
	// the session (id) are placed as the source's are
	cmd.NewID = beside(src.session.ID, rawID("imp"))
	for old := range cmd.AgentIDs {
		cmd.AgentIDs[old] = beside(cmd.NewID, rawID("iag"))
	}
	for old := range cmd.BindingIDs {
		cmd.BindingIDs[old] = beside(cmd.NewID, rawID("ibind"))
	}
	imported, err := s.ImportSession(ctx, cmd, at)
	require.NoError(t, err)
	out := importedForest{ids: cmd.AgentIDs}
	out.forest.session = imported
	for _, ag := range a.Actors {
		if ag.ID == src.one.ID {
			out.forest.one = agentRow(t, s, cmd.AgentIDs[ag.ID])
		}
		if ag.ID == src.two.ID {
			out.forest.two = agentRow(t, s, cmd.AgentIDs[ag.ID])
		}
	}
	return out
}
