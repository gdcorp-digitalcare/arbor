package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// actorLedgerSelect reads a slice of an agent's index joined to the rows it
// points at: a seek on actor_ledger's key, then one probe per row on the
// row's own key (turn_step's, ledger_event's, outbox_event's and message's
// primary keys, message_processed_pos_idx) and its bytes' (ledger_blob's).
// It joins the tables, not turn_step_read and outbox_read: SQLite never
// flattens a view that is itself a join into the right side of a LEFT
// JOIN, so through the views it built each one whole, every step and
// outbox row of the database, on every read (the load test, 2026-11-09).
// The re-key is the views' (a fork's copy at or before its fork_end),
// from the agent's session. The processed join (a consumption's row or a
// withdrawal's, both at the message's processed_pos) says processed_pos > 0 so
// the partial index serves it, not a walk of every message to the agent.
const actorLedgerSelect = `SELECT l.idx, l.entry, l.pos, l.epoch, l.step,
  CASE l.entry WHEN 'step' THEN 'step' WHEN 'outbox' THEN o.kind WHEN 'event' THEN e.kind WHEN 'message' THEN ms.kind ELSE mr.kind END,
  CASE l.entry WHEN 'step' THEN tb.body WHEN 'outbox' THEN ob.body WHEN 'event' THEN e.payload WHEN 'message' THEN ms.payload ELSE mr.payload END,
  coalesce(CASE l.entry WHEN 'step' THEN t.agent_id WHEN 'outbox' THEN o.agent_id WHEN 'event' THEN e.agent_id WHEN 'message' THEN ms.from_agent ELSE mr.from_agent END, ''),
  coalesce(CASE l.entry WHEN 'message' THEN ms.to_agent WHEN 'processed' THEN mr.to_agent WHEN 'withdrawn' THEN mr.to_agent END, ''),
  coalesce(CASE l.entry WHEN 'message' THEN ms.seq WHEN 'processed' THEN mr.seq WHEN 'withdrawn' THEN mr.seq END, 0),
  coalesce(CASE l.entry WHEN 'step' THEN t.committed_at WHEN 'outbox' THEN o.created_at WHEN 'event' THEN e.created_at
                        WHEN 'message' THEN ms.created_at ELSE mr.processed_at END, 0),
  t.processed, t.meter, coalesce(t.final, 0), t.notes, coalesce(t.session_step, 0),
  CASE l.entry WHEN 'step' THEN CASE WHEN t.pos <= s.fork_end THEN s.fork_ids END
               WHEN 'outbox' THEN CASE WHEN o.pos <= s.fork_end THEN s.fork_ids END END
FROM actor_ledger l
LEFT JOIN agent ag ON ag.id = l.agent_id
LEFT JOIN session s ON s.id = ag.session_id
LEFT JOIN turn_step t ON l.entry = 'step' AND t.agent_id = l.agent_id AND t.epoch = l.epoch AND t.step = l.step
LEFT JOIN ledger_blob tb ON tb.sha = t.entries_ref
LEFT JOIN outbox_event o ON l.entry = 'outbox' AND o.pos = l.pos
LEFT JOIN ledger_blob ob ON ob.sha = o.payload_ref
LEFT JOIN ledger_event e ON l.entry = 'event' AND e.pos = l.pos
LEFT JOIN message ms ON l.entry = 'message' AND ms.seq = l.pos
LEFT JOIN message mr ON l.entry IN ('processed', 'withdrawn') AND mr.to_agent = l.agent_id AND mr.processed_pos = l.pos AND mr.processed_pos > 0
WHERE l.agent_id = ? AND EXISTS (SELECT 1 FROM agent a WHERE a.id = l.agent_id AND a.session_id = ?)`

// actorLedgerQuery is ActorLedger's statement and its arguments.
func actorLedgerQuery(sessionID, agentID string, from int64, limit int, backward bool) (string, []any) {
	q := actorLedgerSelect
	args := []any{agentID, sessionID}
	switch {
	case backward && from > 0:
		q += ` AND l.idx <= ? ORDER BY l.idx DESC`
		args = append(args, from)
	case backward:
		q += ` ORDER BY l.idx DESC`
	default:
		q += ` AND l.idx >= ? ORDER BY l.idx`
		args = append(args, from)
	}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return q, args
}

// ActorLedger implements domain.CoordinationStore.
func (s *Store) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	var out []domain.ActorEntry
	err := s.run(ctx, "ActorLedger", func(t *tx) error {
		q, args := actorLedgerQuery(sessionID, agentID, from, limit, backward)
		rows, err := t.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanActorEntry(rows, agentID)
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

func scanActorEntry(r scanner, agentID string) (domain.ActorEntry, error) {
	var e domain.ActorEntry
	var typ, body, processed, cost, notes, rekey sql.NullString
	var at int64
	var final int
	var sessionStep int64
	if err := r.Scan(&e.Index, &e.Entry, &e.Pos, &e.Epoch, &e.Step, &typ, &body, &e.From, &e.To, &e.Seq, &at,
		&processed, &cost, &final, &notes, &sessionStep, &rekey); err != nil {
		return e, err
	}
	e.Kind = domain.ActorEntryKindOf(e.Entry)
	e.Type = typ.String
	var err error
	if e.Body, err = rekeyed(rawOf(body), rekey); err != nil {
		return e, err
	}
	e.At = fromNS(at)
	if e.Kind != domain.ActorRecorded {
		return e, nil
	}
	st := domain.TurnStep{AgentID: agentID, Epoch: e.Epoch, Step: e.Step, Pos: e.Pos, SessionStep: sessionStep, Entries: e.Body,
		Final: final != 0, CommittedAt: e.At}
	if processed.Valid && processed.String != "" {
		if err := json.Unmarshal([]byte(processed.String), &st.Processed); err != nil {
			return e, fmt.Errorf("decode processed: %w", err)
		}
		if len(st.Processed) == 0 {
			st.Processed = nil
		}
	}
	m, _, err := decodeMeterCaps(cost.String, "")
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

// actorIndexRows reads the index rows of a session's agents, for a fork.
func (t *tx) actorIndexRows(sessionID string) ([]domain.ActorIndexRow, error) {
	rows, err := t.Query(`SELECT agent_id, idx, pos, entry, epoch, step FROM actor_ledger
		WHERE agent_id IN (SELECT id FROM agent WHERE session_id = ?) ORDER BY agent_id, idx`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ActorIndexRow
	for rows.Next() {
		var r domain.ActorIndexRow
		if err := rows.Scan(&r.AgentID, &r.Index, &r.Pos, &r.Entry, &r.Epoch, &r.Step); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
