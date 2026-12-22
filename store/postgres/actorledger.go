package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/domain"
)

// actorLedgerQuery is ActorLedger's statement and its arguments: the
// procedure actor_ledger_page (002_procs.sql), which reads a slice of the
// agent's index (actor_ledger) joined to the rows it points at, a seek on
// the index's key and one probe a row on the row's own key, with the
// procedures' enable_seqscan = off (K-25, docs/read-write.md §4.6: sent from
// Go, the statement kept a young plan that scanned ledger_blob a row). The
// limit is optional (0: none) and a bound of 0 or less, backward, is the
// head.
func actorLedgerQuery(sessionID, agentID string, from int64, limit int, backward bool) (string, []any) {
	return `SELECT * FROM actor_ledger_page($1, $2, $3, $4, $5)`, []any{agentID, sessionID, from, limit, backward}
}

// ActorLedger implements domain.CoordinationStore.
func (s *CoordinationStore) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	q, args := actorLedgerQuery(sessionID, agentID, from, limit, backward)
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.ActorEntry, error) { return scanActorEntry(r, agentID) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

func scanActorEntry(r scanner, agentID string) (domain.ActorEntry, error) {
	var e domain.ActorEntry
	var typ *string
	var body, cost, notes []byte
	var at *time.Time
	var processed []int64
	var final bool
	var sessionStep int64
	if err := r.Scan(&e.Index, &e.Entry, &e.Pos, &e.Epoch, &e.Step, &typ, &body, &e.From, &e.To, &e.Seq, &at,
		&processed, &cost, &final, &notes, &sessionStep); err != nil {
		return e, err
	}
	e.Kind = domain.ActorEntryKindOf(e.Entry)
	e.Type = deref(typ)
	e.Body = rawOf(body)
	if at != nil {
		e.At = at.UTC()
	}
	if e.Kind != domain.ActorRecorded {
		return e, nil
	}
	st := domain.TurnStep{AgentID: agentID, Epoch: e.Epoch, Step: e.Step, Pos: e.Pos, SessionStep: sessionStep, Entries: e.Body,
		Processed: processed, Final: final, CommittedAt: e.At}
	if len(st.Processed) == 0 {
		st.Processed = nil
	}
	m, err := decodeMeter(cost)
	if err != nil {
		return e, err
	}
	st.Meter = m
	if st.Notes, err = decodeNotes(notes); err != nil {
		return e, err
	}
	e.Recorded = &st
	return e, nil
}
