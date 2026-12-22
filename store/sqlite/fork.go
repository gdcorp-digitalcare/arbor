package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ForkSession implements domain.CoordinationStore: the origin read whole in
// the transaction, domain.PlanFork's rows written, the ledger sequence moved
// past them.
func (s *Store) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	if err := domain.RenamesPlaced(cmd.NewID, cmd.AgentIDs, cmd.BindingIDs); err != nil {
		return domain.Session{}, err
	}
	var out domain.Session
	err := s.run(ctx, "ForkSession", func(t *tx) error {
		if err := cmd.Validate(); err != nil {
			return err
		}
		if err := domain.PlacedWith(cmd.NewID, cmd.From, "new_id"); err != nil {
			return err
		}
		origin, ok, err := t.getSession(cmd.From)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", cmd.From)
		}
		if origin.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(cmd.From)
		}
		if _, ok, err := t.getSession(cmd.NewID); err != nil {
			return err
		} else if ok {
			return domain.New(domain.CodeDuplicate, "session \""+cmd.NewID+"\" already exists")
		}
		src, err := t.forkSource(origin)
		if err != nil {
			return err
		}
		next, err := t.pos()
		if err != nil {
			return err
		}
		plan, err := domain.PlanFork(src, cmd, now, func() int64 { next++; return next })
		if err != nil {
			return err
		}
		for _, a := range plan.Agents {
			if ok, err := t.agentExists(a.ID); err != nil {
				return err
			} else if ok {
				return domain.New(domain.CodeDuplicate, "agent \""+a.ID+"\" already exists")
			}
		}
		for _, b := range plan.Bindings {
			if bs, err := t.bindings(`id = ?`, b.ID); err != nil {
				return err
			} else if len(bs) > 0 {
				return domain.New(domain.CodeDuplicate, "binding \""+b.ID+"\" already exists")
			}
		}
		if err := t.writeFork(plan); err != nil {
			return err
		}
		if _, err := t.Exec(`UPDATE ledger_pos SET pos = ? WHERE id = 1`, next); err != nil {
			return err
		}
		if err := t.owe(plan.Session, domain.ModuleSessionForked, domain.ForkRenames(cmd, plan.Agents)); err != nil {
			return err
		}
		if plan.Session.Status == domain.SessionClosed {
			// born closed (domain.ForkBornClosed): the close's calls, after the fork's
			if err := t.owe(plan.Session, domain.ModuleSessionClosed, nil); err != nil {
				return err
			}
		}
		for _, a := range plan.Agents {
			if a.Status != domain.AgentClosed {
				t.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: plan.Session.ID})
			}
		}
		out = plan.Session
		return nil
	})
	return out, err
}

// forkSource reads everything of a session a fork needs.
func (t *tx) forkSource(origin domain.Session) (domain.ForkSource, error) {
	src := domain.ForkSource{Session: origin}
	agents, err := t.agents(`session_id = ?`, origin.ID)
	if err != nil {
		return src, err
	}
	for _, a := range agents {
		src.Agents = append(src.Agents, *a)
	}
	msgs, err := t.messages(`session_id = ?`, origin.ID)
	if err != nil {
		return src, err
	}
	for _, m := range msgs {
		src.Messages = append(src.Messages, *m)
	}
	// the plan reads the steps and the outbox as a read of the origin
	// returns them; writeFork shares the origin's blobs (by origin position)
	rows, err := t.Query(`SELECT `+stepCols+` FROM turn_step_read WHERE session_id = ? ORDER BY pos`, origin.ID)
	if err != nil {
		return src, err
	}
	for rows.Next() {
		st, err := scanStep(rows)
		if err != nil {
			rows.Close()
			return src, err
		}
		src.Steps = append(src.Steps, st)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return src, err
	}
	if src.Outbox, err = t.outboxRows(`agent_id IN (SELECT id FROM agent WHERE session_id = ?)`, origin.ID); err != nil {
		return src, err
	}
	events, err := t.eventRows(origin.ID, 0)
	if err != nil {
		return src, err
	}
	for _, e := range events {
		src.Events = append(src.Events, domain.ForkEventRow{Pos: e.Pos, AgentID: e.FromAgent, Epoch: e.Epoch, Kind: e.Kind, Payload: e.Payload, At: e.At})
	}
	binds, err := t.bindings(`session_id = ?`, origin.ID)
	if err != nil {
		return src, err
	}
	for _, b := range binds {
		src.Bindings = append(src.Bindings, *b)
	}
	if src.Index, err = t.actorIndexRows(origin.ID); err != nil {
		return src, err
	}
	if src.WriteEnds, err = t.writeEnds(origin.ID); err != nil {
		return src, err
	}
	if src.Rekey, err = t.forkRekey(origin.ID); err != nil {
		return src, err
	}
	return src, nil
}

// forkRekey is a session's rekey-on-read (domain.ForkRekey): zero unless it
// is a fork.
func (t *tx) forkRekey(session string) (domain.ForkRekey, error) {
	var ids sql.NullString
	var r domain.ForkRekey
	if err := t.QueryRow(`SELECT fork_ids, fork_end FROM session WHERE id = ?`, session).Scan(&ids, &r.Through); err != nil {
		return r, err
	}
	if ids.Valid && ids.String != "" {
		if err := json.Unmarshal([]byte(ids.String), &r.IDs); err != nil {
			return r, fmt.Errorf("decode fork_ids: %w", err)
		}
	}
	return r, nil
}

// writeFork inserts a fork plan's rows at their planned positions: its
// step entries and outbox payloads the origin's blobs, shared (read with
// plan.Rekey), its rows' origin positions, and the origin's fork event.
func (t *tx) writeFork(plan domain.ForkPlan) error {
	if err := t.writePlan(plan, false); err != nil {
		return err
	}
	if plan.Rekey.IDs != nil {
		if _, err := t.Exec(`UPDATE session SET fork_ids = ?, fork_end = ? WHERE id = ?`, mustJSON(plan.Rekey.IDs), plan.Rekey.Through, plan.Session.ID); err != nil {
			return err
		}
	}
	for p, o := range plan.OriginPos {
		if _, err := t.Exec(`INSERT INTO ledger_origin (pos, origin_pos) VALUES (?, ?)`, p, o); err != nil {
			return err
		}
	}
	oe := plan.OriginEvent
	if _, err := t.Exec(`INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at) VALUES (?, ?, '', 0, ?, ?, ?)`,
		oe.Pos, plan.Session.ForkedFrom.Session, oe.Kind, jsonText(oe.Payload), ns(oe.At)); err != nil {
		return err
	}
	// the origin's write is its fork event
	return t.writeEnd(plan.Session.ForkedFrom.Session, oe.Pos)
}

// writePlan inserts a plan's own rows at their planned positions (a fork's
// or an import's): the session, its agents, messages, steps, outbox rows,
// events, bindings, actor index and write ends. own says the plan's step
// entries and outbox payloads are the session's own bytes (an import:
// stored as blobs); else they are the origin's blobs, shared, by origin
// position (a fork).
func (t *tx) writePlan(plan domain.ForkPlan, own bool) error {
	if err := t.insertSession(plan.Session); err != nil {
		return err
	}
	for _, a := range plan.Agents {
		if err := t.insertAgent(a); err != nil {
			return err
		}
	}
	for _, m := range plan.Messages {
		if _, err := t.Exec(`INSERT INTO message (`+messageCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.Seq, m.ID, m.SessionID, m.ToAgent, m.FromAgent, string(m.Kind), jsonText(m.Payload), ns(m.DeliverAt), m.TraceContext, ns(m.CreatedAt),
			nsp(m.ProcessedAt), m.ProcessedEpoch, m.ProcessedPos, viaText(m.Via), speakerText(m.Speaker), m.Withdrawn); err != nil {
			return err
		}
	}
	for _, st := range plan.Steps {
		processed := st.Processed
		if processed == nil {
			processed = []int64{}
		}
		if own {
			ref, err := t.putBlob(st.Entries)
			if err != nil {
				return err
			}
			if _, err := t.Exec(stepInsert, st.AgentID, st.Epoch, st.Step, st.Pos, st.SessionStep, ref, mustJSON(processed), meterText(st.Meter), boolInt(st.Final), ns(st.CommittedAt), notesText(st.Notes), jsonText(st.Projection)); err != nil {
				return err
			}
			continue
		}
		// the origin's blob, shared: the fork reads it with plan.Rekey
		if _, err := t.Exec(`INSERT INTO turn_step (agent_id, session_id, epoch, step, pos, session_step, entries_ref, processed, meter, final, committed_at, notes, projection)
			VALUES (?1, (SELECT session_id FROM agent WHERE id = ?1), ?2, ?3, ?4, ?11, (SELECT entries_ref FROM turn_step WHERE pos = ?5), ?6, ?7, ?8, ?9, ?10, ?12)`,
			st.AgentID, st.Epoch, st.Step, st.Pos, plan.OriginPos[st.Pos], mustJSON(processed), meterText(st.Meter), boolInt(st.Final), ns(st.CommittedAt), notesText(st.Notes), st.SessionStep, jsonText(st.Projection)); err != nil {
			return err
		}
	}
	// a copied actor whose newest copied step is not final has its turn open
	for _, a := range plan.Agents {
		open, err := t.unfinished(&a)
		if err != nil {
			return err
		}
		if open {
			if _, err := t.Exec(`INSERT INTO agent_open_turn (agent_id) VALUES (?)`, a.ID); err != nil {
				return err
			}
		}
	}
	for _, e := range plan.Outbox {
		if own {
			if err := t.insertOutbox(e); err != nil {
				return err
			}
			continue
		}
		var ref sql.NullString
		if err := t.QueryRow(`SELECT payload_ref FROM outbox_event WHERE pos = ?`, plan.OriginPos[e.Pos]).Scan(&ref); err != nil {
			return err
		}
		var r any
		if ref.Valid {
			r = ref.String
		}
		if err := t.insertOutboxRef(e, r); err != nil {
			return err
		}
	}
	for _, ev := range plan.Events {
		if _, err := t.Exec(`INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			ev.Pos, plan.Session.ID, ev.AgentID, ev.Epoch, ev.Kind, jsonText(ev.Payload), ns(ev.At)); err != nil {
			return err
		}
	}
	for _, b := range plan.Bindings {
		if err := t.insertBinding(b); err != nil {
			return err
		}
	}
	for _, r := range plan.Index {
		if _, err := t.Exec(`INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step) VALUES (?, ?, ?, ?, ?, ?)`,
			r.AgentID, r.Index, r.Pos, r.Entry, r.Epoch, r.Step); err != nil {
			return err
		}
	}
	for _, end := range plan.WriteEnds {
		if err := t.writeEnd(plan.Session.ID, end); err != nil {
			return err
		}
	}
	return nil
}

// ImportSession implements domain.CoordinationStore: domain.PlanImport's
// rows written in the transaction, the plan's bytes stored as the
// session's own blobs, the ledger sequence moved past them.
func (s *Store) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	if err := domain.RenamesPlaced(cmd.NewID, cmd.AgentIDs, cmd.BindingIDs); err != nil {
		return domain.Session{}, err
	}
	var out domain.Session
	err := s.run(ctx, "ImportSession", func(t *tx) error {
		if err := cmd.Validate(); err != nil {
			return err
		}
		if _, ok, err := t.getSession(cmd.NewID); err != nil {
			return err
		} else if ok {
			return domain.New(domain.CodeDuplicate, "session \""+cmd.NewID+"\" already exists")
		}
		next, err := t.pos()
		if err != nil {
			return err
		}
		plan, err := domain.PlanImport(cmd, now, func() int64 { next++; return next })
		if err != nil {
			return err
		}
		for _, a := range plan.Agents {
			if ok, err := t.agentExists(a.ID); err != nil {
				return err
			} else if ok {
				return domain.New(domain.CodeDuplicate, "agent \""+a.ID+"\" already exists")
			}
		}
		for _, b := range plan.Bindings {
			if bs, err := t.bindings(`id = ?`, b.ID); err != nil {
				return err
			} else if len(bs) > 0 {
				return domain.New(domain.CodeDuplicate, "binding \""+b.ID+"\" already exists")
			}
		}
		if err := t.writePlan(plan, true); err != nil {
			return err
		}
		if _, err := t.Exec(`UPDATE ledger_pos SET pos = ? WHERE id = 1`, next); err != nil {
			return err
		}
		if err := t.oweCalls(domain.ImportCallsOf(plan.Session, cmd, domain.ImportRenames(cmd, plan.Agents))); err != nil {
			return err
		}
		if plan.Session.Status == domain.SessionClosed {
			// born closed (domain.ForkBornClosed): the close's calls, after the import's
			if err := t.owe(plan.Session, domain.ModuleSessionClosed, nil); err != nil {
				return err
			}
		}
		for _, a := range plan.Agents {
			if a.Status != domain.AgentClosed {
				t.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: plan.Session.ID})
			}
		}
		out = plan.Session
		return nil
	})
	return out, err
}

// stampOrigin fills LedgerEntry.OriginPos for the rows a fork copied and
// LedgerEntry.ForkPoint for the rows that end a write of session.
func (t *tx) stampOrigin(session string, out []domain.LedgerEntry) error {
	if len(out) == 0 {
		return nil
	}
	origin := map[int64]int64{}
	if err := t.scanPairs(origin, `SELECT pos, origin_pos FROM ledger_origin WHERE pos BETWEEN ? AND ?`, out[0].Pos, out[len(out)-1].Pos); err != nil {
		return err
	}
	ends := map[int64]int64{}
	if err := t.scanPairs(ends, `SELECT pos, pos FROM write_end WHERE session_id = ? AND pos BETWEEN ? AND ?`, session, out[0].Pos, out[len(out)-1].Pos); err != nil {
		return err
	}
	for i := range out {
		out[i].OriginPos = origin[out[i].Pos]
		_, out[i].ForkPoint = ends[out[i].Pos]
	}
	return nil
}

// scanPairs reads rows of two integers into into.
func (t *tx) scanPairs(into map[int64]int64, query string, args ...any) error {
	rows, err := t.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v int64
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		into[k] = v
	}
	return rows.Err()
}

// writeEnds is session's write ends, ascending.
func (t *tx) writeEnds(session string) ([]int64, error) {
	rows, err := t.Query(`SELECT pos FROM write_end WHERE session_id = ? ORDER BY pos`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var p int64
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
