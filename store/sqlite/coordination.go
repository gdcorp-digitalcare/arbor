package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ---- sessions -------------------------------------------------------------

// externalIDTakenQuery is the session of an app holding an external id. Its
// last clause, the id not empty, is session_external_id_idx's own condition: SQLite uses
// a partial index only for a WHERE that implies the index's, and without it
// the read walks every session of the app, so an open grows with the app.
const externalIDTakenQuery = `SELECT id FROM session WHERE app = ? AND external_id = ? AND external_id <> ''`

func (s *Store) CreateSession(ctx context.Context, ses domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	if err := domain.RowsPlaced(ses.ID, roots, bindings); err != nil {
		return err
	}
	kind, err := domain.ParseSessionKind(string(ses.Kind))
	if err != nil {
		return err
	}
	ses.Kind = kind
	if ses.Predecessor != "" {
		if err := domain.PlacedWith(ses.ID, ses.Predecessor, "id"); err != nil {
			return err
		}
	}
	return s.run(ctx, "CreateSession", func(t *tx) error {
		if _, ok, err := t.getSession(ses.ID); err != nil {
			return err
		} else if ok {
			return domain.New(domain.CodeDuplicate, fmt.Sprintf("session %q already exists", ses.ID))
		}
		if ses.ExternalID != "" {
			var other string
			err := t.QueryRow(externalIDTakenQuery, ses.App, ses.ExternalID).Scan(&other)
			if err != nil && !isNoRows(err) {
				return err
			}
			if err == nil {
				return domain.New(domain.CodeDuplicate, fmt.Sprintf("session with external_id %q already exists in app %q", ses.ExternalID, ses.App)).
					WithDetails(domain.FieldDetail("external_id", "duplicate", other))
			}
		}
		for _, a := range roots {
			if ok, err := t.agentExists(a.ID); err != nil {
				return err
			} else if ok {
				return domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", a.ID))
			}
		}
		// a successor continues its predecessor (model.md §2.1 "The
		// successor"): judged and linked in this transaction
		if ses.Predecessor != "" {
			pred, ok, err := t.getSession(ses.Predecessor)
			if err != nil {
				return err
			}
			var p *domain.Session
			if ok {
				p = &pred
			}
			if err := domain.SuccessorLinkRefusal(ses, p); err != nil {
				return err
			}
		}
		if err := t.partitionNotErasing(ses); err != nil {
			return err
		}
		if err := t.partitionAdmits(ses); err != nil {
			return err
		}
		rootIDs := make(map[string]bool, len(roots))
		for _, a := range roots {
			rootIDs[a.ID] = true
		}
		if err := t.checkBindings(ses.ID, bindings, func(id string) bool { return rootIDs[id] }); err != nil {
			return err
		}
		if err := t.insertSession(ses); err != nil {
			return err
		}
		if ses.Predecessor != "" {
			// the link, both ways, and the owed open acknowledged in this write
			if _, err := t.Exec(`UPDATE session SET successor = ? WHERE id = ?`, ses.ID, ses.Predecessor); err != nil {
				return err
			}
			if _, err := t.Exec(`DELETE FROM lifecycle_call WHERE session_id = ? AND call_name = ?`, ses.Predecessor, domain.KernelSessionSuccessor); err != nil {
				return err
			}
		}
		for _, a := range roots {
			a.Path = "/" + a.ID
			a.InitialProjection = a.Projection
			if err := t.insertAgent(a); err != nil {
				return err
			}
		}
		for _, m := range boots {
			if _, err := t.insertMessage(m, m.DeliverAt); err != nil {
				return err
			}
			t.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID})
		}
		for _, p := range ses.Participants {
			if err := t.insertParticipantEvent(ses.ID, domain.LedgerEventParticipantJoined, p, p.JoinedAt); err != nil {
				return err
			}
		}
		for _, a := range roots {
			if !domain.IsExposed(a) {
				continue // an internal root has no stream (docs/2026-11-06-design-exposure.md D3)
			}
			if err := t.addBinding(domain.StreamBinding(a), ""); err != nil {
				return err
			}
		}
		for _, b := range bindings {
			b.Session = ses.ID
			if err := t.addBinding(b, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

// partitionErasingQuery is CreateSession's read of the partition's mark:
// the table's primary key, one entry.
const partitionErasingQuery = `SELECT until FROM partition_erasing WHERE app = ? AND partition = ?`

// partitionNotErasing refuses a session whose partition an erase has
// marked (Sessions.MarkPartitionErasing) and whose own time the mark has
// not ended: a read of the mark's primary key, inside the create's
// transaction, which the store's single writer serializes with the mark's
// own write.
func (t *tx) partitionNotErasing(ses domain.Session) error {
	if ses.Partition == "" {
		return nil
	}
	var until int64
	err := t.QueryRow(partitionErasingQuery, ses.App, ses.Partition).Scan(&until)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if ns(ses.CreatedAt) < until {
		return domain.PartitionErasing(ses.App, ses.Partition, time.Unix(0, until))
	}
	return nil
}

// MarkPartitionErasing implements domain.Sessions: one write under the
// single writer, the later until of the two kept, a zero until deleting.
func (s *Store) MarkPartitionErasing(ctx context.Context, app, partition string, until time.Time) error {
	if err := domain.ValidPartitionMark(app, partition); err != nil {
		return err
	}
	return s.run(ctx, "MarkPartitionErasing", func(t *tx) error {
		if until.IsZero() {
			_, err := t.Exec(`DELETE FROM partition_erasing WHERE app = ? AND partition = ?`, app, partition)
			return err
		}
		_, err := t.Exec(`INSERT INTO partition_erasing (app, partition, until) VALUES (?, ?, ?)
			ON CONFLICT (app, partition) DO UPDATE SET until = max(until, excluded.until)`, app, partition, ns(until.Truncate(time.Microsecond)))
		return err
	})
}

// partitionAdmits applies the partition's mode (domain.PartitionRefusal)
// to a session about to be created, inside the create's transaction: the
// store's lock serializes every write, so two opens of a one partition
// cannot both pass. A session the mode cannot refuse reads nothing.
func (t *tx) partitionAdmits(ses domain.Session) error {
	if ses.Partition == "" || !ses.PartitionMode.Exclusive() || ses.ForkedFrom != nil || ses.Kind == domain.SessionReplay {
		return nil
	}
	rows, err := t.Query(`SELECT `+sessionReadCols+` FROM session WHERE app = ? AND partition = ? AND forked_from IS NULL AND kind = 'live'`, ses.App, ses.Partition)
	if err != nil {
		return err
	}
	defer rows.Close()
	var in []domain.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return err
		}
		in = append(in, s)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	continuing, err := t.continuing(ses.App, ses.Partition)
	if err != nil {
		return err
	}
	return domain.PartitionRefusal(ses, in, continuing)
}

// continuing is the sessions of the app's partition that owe their
// successor's open (domain.PartitionRefusal's continuing).
func (t *tx) continuing(app, partition string) ([]string, error) {
	rows, err := t.Query(`SELECT session_id FROM lifecycle_call WHERE call_name = ? AND app = ? AND partition = ?`, domain.KernelSessionSuccessor, app, partition)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// EnsureRootInstance implements domain.CoordinationStore (model.md §4
// "Route modes"): one transaction under the store's lock, so the find and
// the create are one step; agent_open_instance_idx backs it.
func (s *Store) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	if err := domain.RowsPlaced(inst.Agent.SessionID, []domain.Agent{inst.Agent}, inst.Bindings); err != nil {
		return domain.Agent{}, false, err
	}
	var out domain.Agent
	var created bool
	err := s.run(ctx, "EnsureRootInstance", func(t *tx) error {
		a := inst.Agent
		ses, ok, err := t.getSession(a.SessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", a.SessionID)
		}
		if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(ses.ID)
		}
		if ses.Status != domain.SessionRunning {
			return domain.Conflict(domain.CodeSessionClosing, "session "+ses.ID+" is "+string(ses.Status)+"; no instance opens in it").WithRetryable(false)
		}
		rows, err := t.agents(`session_id = ? AND parent_id = '' AND instance_key = ?`, a.SessionID, a.InstanceKey)
		if err != nil {
			return err
		}
		previous := ""
		for _, cur := range rows { // creation order: the last ended one is the newest
			if cur.Template() != inst.Definition {
				continue
			}
			if cur.Status != domain.AgentClosed && cur.Status != domain.AgentClosing {
				out = *cur
				return nil
			}
			previous = cur.ID
		}
		// every root closing or closed: the session is ending (defect pass P7)
		var roots, live int
		if err := t.QueryRow(`SELECT count(*), coalesce(sum(status NOT IN ('closing', 'closed')), 0) FROM agent WHERE session_id = ? AND parent_id = ''`, a.SessionID).Scan(&roots, &live); err != nil {
			return err
		}
		if roots > 0 && live == 0 {
			return domain.ErrSessionEnding(a.SessionID)
		}
		if ok, err := t.agentExists(a.ID); err != nil {
			return err
		} else if ok {
			return domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", a.ID))
		}
		if err := t.checkBindings(a.SessionID, inst.Bindings, func(id string) bool { return id == a.ID }); err != nil {
			return err
		}
		start, err := t.pos()
		if err != nil {
			return err
		}
		a.ParentID = ""
		a.Path = "/" + a.ID
		if a.CreatedAt.IsZero() {
			a.CreatedAt = now
		}
		a.InitialProjection = a.Projection
		if err := t.insertAgent(a); err != nil {
			return err
		}
		if _, err := t.insertMessage(inst.Boot, now); err != nil {
			return err
		}
		t.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID})
		if domain.IsExposed(a) {
			if err := t.addBinding(domain.StreamBinding(a), ""); err != nil {
				return err
			}
		}
		for _, b := range inst.Bindings {
			b.Session = a.SessionID
			if err := t.addBinding(b, ""); err != nil {
				return err
			}
		}
		payload := mustJSON(domain.InstanceOpenedPayload{AgentID: a.ID, Definition: inst.Definition, Key: a.InstanceKey, Previous: previous})
		if err := t.insertEvent(a.SessionID, a.ID, 0, domain.LedgerEventInstanceOpened, json.RawMessage(payload), now); err != nil {
			return err
		}
		if err := t.deliver(start, ""); err != nil {
			return err
		}
		got, err := t.getAgent(a.ID)
		if err != nil {
			return err
		}
		out, created = *got, true
		return nil
	})
	return out, created, err
}

// ---- participants ---------------------------------------------------------

// JoinParticipant implements domain.CoordinationStore (domain.PlanJoin),
// in one transaction under the store's lock.
func (s *Store) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	var out domain.Participant
	err := s.run(ctx, "JoinParticipant", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", sessionID)
		}
		if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(ses.ID)
		}
		if ses.Status != domain.SessionRunning {
			return domain.Conflict(domain.CodeSessionClosing, "session "+sessionID+" is "+string(ses.Status)+"; no one joins it").WithRetryable(false)
		}
		joined, err := domain.PlanJoin(ses.Participants, p, max)
		if err != nil {
			return err
		}
		if err := t.setParticipants(sessionID, append(ses.Participants, joined)); err != nil {
			return err
		}
		out = joined
		return t.delivering(func() error {
			return t.insertParticipantEvent(sessionID, domain.LedgerEventParticipantJoined, joined, joined.JoinedAt)
		})
	})
	return out, err
}

// LeaveParticipant implements domain.CoordinationStore (domain.PlanLeave).
func (s *Store) LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (domain.Participant, error) {
	var out domain.Participant
	err := s.run(ctx, "LeaveParticipant", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", sessionID)
		}
		if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(ses.ID)
		}
		list, left, changed, err := domain.PlanLeave(ses.Participants, participantID, now)
		if err != nil {
			return err
		}
		out = left
		if !changed {
			return nil
		}
		if err := t.setParticipants(sessionID, list); err != nil {
			return err
		}
		return t.delivering(func() error { return t.insertParticipantEvent(sessionID, domain.LedgerEventParticipantLeft, left, now) })
	})
	return out, err
}

// IdentifyParticipant implements domain.CoordinationStore (domain.PlanIdentify).
func (s *Store) IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	var out domain.Participant
	err := s.run(ctx, "IdentifyParticipant", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", sessionID)
		}
		if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(ses.ID)
		}
		list, p, changed, identified, err := domain.PlanIdentify(ses.Participants, participantID, subject, audience, scopes)
		if err != nil {
			return err
		}
		out = p
		if !changed {
			return nil
		}
		if err := t.setParticipants(sessionID, list); err != nil {
			return err
		}
		if !identified {
			return nil // a scopes refresh: the row alone, no event
		}
		return t.delivering(func() error {
			return t.insertParticipantEvent(sessionID, domain.LedgerEventParticipantIdentified, p, now)
		})
	})
	return out, err
}

func (s *Store) GetSession(ctx context.Context, id string) (domain.Session, error) {
	var out domain.Session
	err := s.run(ctx, "GetSession", func(t *tx) error {
		ses, ok, err := t.getSession(id)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", id)
		}
		out = ses
		return nil
	})
	return out, err
}

func (s *Store) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	if err := f.Check(); err != nil {
		return nil, err
	}
	var out []domain.Session
	err := s.run(ctx, "FindSessions", func(t *tx) error {
		text, args := findSQL(f)
		rows, err := t.Query(text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			ses, err := scanSession(rows)
			if err != nil {
				return err
			}
			out = append(out, ses)
		}
		return rows.Err()
	})
	return out, err
}

// TallySessions implements domain.Sessions: the listing's aggregate, one
// statement a part asked for (sessionlist.go), all in one transaction.
func (s *Store) TallySessions(ctx context.Context, f domain.SessionFilter, tq domain.TallyQuery) (domain.SessionTally, error) {
	if err := tq.Check(f); err != nil {
		return domain.SessionTally{}, err
	}
	tq = tq.Normalize()
	var out domain.SessionTally
	err := s.run(ctx, "TallySessions", func(t *tx) error {
		if tq.Counts || tq.Step > 0 {
			type gkey struct {
				chip, outcome string
				needs         bool
			}
			type bkey struct {
				idx           int64
				chip, outcome string
			}
			groups, buckets := map[gkey]int{}, map[bkey]int{}
			var oldest int64
			for _, live := range tallyPasses(f) {
				text, args := tallySQL(f, tq, live)
				rows, err := t.Query(text, args...)
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var idx, first int64
					var chip, outcome string
					var needs, n int
					if tq.Step > 0 {
						err = rows.Scan(&idx, &chip, &outcome, &needs, &n, &first)
					} else {
						err = rows.Scan(&chip, &outcome, &needs, &n, &first)
					}
					if err != nil {
						return err
					}
					groups[gkey{chip, outcome, needs != 0}] += n
					if oldest == 0 || first < oldest {
						oldest = first
					}
					if tq.Step > 0 && idx >= 0 {
						buckets[bkey{idx, chip, outcome}] += n
					}
				}
				if err := rows.Err(); err != nil {
					return err
				}
			}
			if tq.Counts {
				for k, n := range groups {
					out.Groups = append(out.Groups, domain.SessionTallyGroup{State: k.chip, Outcome: k.outcome, NeedsMe: k.needs, Count: n})
					out.Total += n
				}
				if out.Total > 0 {
					c := fromNS(oldest)
					out.Oldest = &c
				}
			}
			if tq.Step > 0 {
				for k, n := range buckets {
					out.Buckets = append(out.Buckets, domain.SessionTallyBucket{State: k.chip, Outcome: k.outcome, Count: n, At: tq.From.Add(time.Duration(k.idx) * tq.Step).UTC()})
				}
				text, args := olderSQL(f, tq)
				if err := t.QueryRow(text, args...).Scan(&out.Older); err != nil {
					return err
				}
			}
		}
		if tq.Oldest && !tq.Counts {
			text, args := oldestSQL(f)
			var oldest sql.NullInt64
			if err := t.QueryRow(text, args...).Scan(&oldest); err != nil {
				return err
			}
			out.Oldest = fromNSP(oldest)
		}
		if tq.ByRevision {
			text, args := revisionsSQL(f)
			rows, err := t.Query(text, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var r domain.SessionTallyRevision
				var status string
				if err := rows.Scan(&r.Revision, &status, &r.Count); err != nil {
					return err
				}
				r.Status = domain.SessionStatus(status)
				out.Revisions = append(out.Revisions, r)
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		if tq.Facets {
			text, args := partitionsSQL(f)
			rows, err := t.Query(text, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var p string
				if err := rows.Scan(&p); err != nil {
					return err
				}
				out.Partitions = append(out.Partitions, p)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if len(out.Partitions) > domain.MaxFacetPartitions {
				out.Partitions, out.MorePartitions = out.Partitions[:domain.MaxFacetPartitions], true
			}
			text, args = placementsSQL(f)
			if err := t.QueryRow(text, args...).Scan(&out.Placements); err != nil {
				return err
			}
			var since sql.NullInt64
			text, args = sinceSQL(f)
			if err := t.QueryRow(text, args...).Scan(&since); err != nil {
				return err
			}
			out.Since = fromNSP(since)
		}
		return nil
	})
	if err != nil {
		return domain.SessionTally{}, err
	}
	out.Sort()
	return out, nil
}

// ListPartitions implements domain.CoordinationStore.
func (s *Store) ListPartitions(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	out := []domain.PartitionSummary{}
	err := s.run(ctx, "ListPartitions", func(t *tx) error {
		rows, err := t.Query(`SELECT s.partition, count(*), sum(CASE WHEN s.status = 'running' THEN 1 ELSE 0 END),
			max(max(s.created_at), coalesce((SELECT max(a.last_turn_at) FROM agent a WHERE a.session_id IN
				(SELECT x.id FROM session x WHERE x.app = s.app AND x.partition = s.partition)), 0)),
			coalesce((SELECT r.id FROM session r WHERE r.app = s.app AND r.partition = s.partition AND r.status = 'running' AND r.forked_from IS NULL AND r.kind = 'live'
				ORDER BY r.created_at DESC, r.id DESC LIMIT 1), '')
			FROM session s WHERE s.app = ? AND s.partition <> '' GROUP BY s.partition ORDER BY s.partition`, app)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p domain.PartitionSummary
			var last int64
			if err := rows.Scan(&p.Partition, &p.Sessions, &p.Running, &last, &p.RunningSession); err != nil {
				return err
			}
			p.LastActivity = fromNS(last)
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

func (s *Store) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	var out []domain.Agent
	err := s.run(ctx, "ListAgents", func(t *tx) error {
		if _, ok, err := t.getSession(sessionID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("session", sessionID)
		}
		agents, err := t.agents(`session_id = ?`, sessionID)
		if err != nil {
			return err
		}
		for _, a := range agents {
			out = append(out, *a)
		}
		return nil
	})
	return out, err
}

func (s *Store) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	var out domain.Agent
	err := s.run(ctx, "GetAgent", func(t *tx) error {
		a, err := t.getAgent(id)
		if err != nil {
			return err
		}
		if a == nil {
			return domain.NotFound("agent", id)
		}
		out = *a
		return nil
	})
	return out, err
}

// AppendEvents implements domain.CoordinationStore: events outside a step,
// at the next positions, in one transaction.
func (s *Store) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	return s.run(ctx, "AppendEvents", func(t *tx) error {
		if ses, ok, err := t.getSession(sessionID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("session", sessionID)
		} else if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(sessionID)
		}
		for _, ev := range events {
			if ev.AgentID == "" {
				continue
			}
			a, err := t.getAgent(ev.AgentID)
			if err != nil {
				return err
			}
			if a == nil || a.SessionID != sessionID {
				return domain.NotFound("agent", ev.AgentID)
			}
		}
		return t.delivering(func() error {
			for _, ev := range events {
				if err := t.insertEvent(sessionID, ev.AgentID, 0, ev.Kind, ev.Payload, now); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// SetCaps implements domain.CoordinationStore.
func (s *Store) SetCaps(ctx context.Context, sessionID, agentID string, caps []domain.Cap) error {
	if err := domain.ValidateCaps(caps, agentID == "", "caps"); err != nil {
		return err
	}
	return s.run(ctx, "SetCaps", func(t *tx) error {
		if ses, ok, err := t.getSession(sessionID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("session", sessionID)
		} else if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(sessionID)
		}
		if agentID == "" {
			_, err := t.Exec(`UPDATE session SET caps = ? WHERE id = ?`, capsText(caps), sessionID)
			return err
		}
		a, err := t.getAgent(agentID)
		if err != nil {
			return err
		}
		if a == nil || a.SessionID != sessionID {
			return domain.NotFound("agent", agentID)
		}
		_, err = t.Exec(`UPDATE agent SET caps = ? WHERE id = ?`, capsText(caps), agentID)
		return err
	})
}

// ---- messages -------------------------------------------------------------

func (s *Store) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if err := domain.CheckMessageID(m); err != nil {
		return 0, false, err
	}
	var stored bool
	var seq int64
	err := s.run(ctx, "InsertMessage", func(t *tx) error {
		to, err := t.getAgent(m.ToAgent)
		if err != nil {
			return err
		}
		if to == nil {
			if ses, ok, err := t.getSession(m.SessionID); err == nil && ok && ses.Status == domain.SessionArchived {
				return domain.ErrSessionArchived(ses.ID)
			}
			return domain.NotFound("agent", m.ToAgent)
		}
		// idempotent on the message's id within its session: a post made
		// again under the same id answers the stored one
		if err := t.QueryRow(`SELECT seq FROM message WHERE session_id = ? AND message_id = ? LIMIT 1`, m.SessionID, m.ID).Scan(&seq); err == nil {
			return nil // held: stored stays false
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// the insert's precondition (Message.IfLedgerHead, docs/held-calls.md
		// H5), after the id probe so a repeat is answered as it was. The head
		// is read in the transaction that makes the insert, and a commit moves
		// it in one of its own: both run in s.run, under the store's one
		// mutex and its one connection (sqlite.go), so none lands between.
		if m.IfLedgerHead != nil && to.LedgerHead != *m.IfLedgerHead {
			return domain.ErrActorMoved(to.ID)
		}
		if to.Status == domain.AgentClosed { // never claimed again: stored, it would never be consumed
			return domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", to.ID)).WithRetryable(false)
		}
		if to.Status == domain.AgentClosing { // its close would consume it unread (defect pass P6)
			return domain.ErrAgentClosing(to.ID)
		}
		if err := t.addressable(m.FromAgent, to); err != nil {
			return err
		}
		var pending int
		if err := t.QueryRow(`SELECT count(*) FROM message WHERE to_agent = ? AND processed_at IS NULL`, to.ID).Scan(&pending); err != nil {
			return err
		}
		if pending >= domain.MaxInbox {
			return domain.ErrInboxFull(to.ID)
		}
		seq, err = t.insertMessage(m, now)
		if err != nil {
			return err
		}
		stored = true
		deliver := m.DeliverAt
		if deliver.IsZero() {
			deliver = now
		}
		if !deliver.After(now) {
			t.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID})
		}
		return nil
	})
	return seq, stored && err == nil, err
}

// MessageByID implements domain.Inbox: one probe of message_id_idx, the
// lowest seq first (messages reads in seq order).
func (s *Store) MessageByID(ctx context.Context, sessionID, id string) (domain.Message, bool, error) {
	var out domain.Message
	var found bool
	err := s.run(ctx, "MessageByID", func(t *tx) error {
		ms, err := t.messages(`session_id = ? AND message_id = ?`, sessionID, id)
		if err != nil || len(ms) == 0 {
			return err
		}
		out, found = *ms[0], true
		return nil
	})
	return out, found && err == nil, err
}

func (s *Store) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	var out []domain.Message
	err := s.run(ctx, "PeekDue", func(t *tx) error {
		if ok, err := t.agentExists(agentID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("agent", agentID)
		}
		var err error
		out, err = t.due(agentID, now)
		return err
	})
	return out, err
}

// AdvanceClock implements domain.Sessions: in one write under the
// store's single writer (a claim or a commit is wholly before or after
// it), the session's messages due later than now moved earlier by by, its
// offset grown, a clock_advanced fact, and a work notice for each actor
// whose message became due.
func (s *Store) AdvanceClock(ctx context.Context, sessionID string, by time.Duration, now time.Time) (domain.ClockAdvance, error) {
	if err := domain.ValidClockAdvance(by); err != nil {
		return domain.ClockAdvance{}, err
	}
	var out domain.ClockAdvance
	err := s.run(ctx, "AdvanceClock", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil {
			return err
		} else if !ok {
			return domain.NotFound("session", sessionID)
		} else if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(sessionID)
		}
		rows, err := t.Query(`UPDATE message SET deliver_at = deliver_at - ? WHERE session_id = ? AND processed_at IS NULL AND deliver_at > ?
			RETURNING to_agent, deliver_at`, int64(by), sessionID, ns(now))
		if err != nil {
			return err
		}
		var due []string
		for rows.Next() {
			var agent string
			var at int64
			if err := rows.Scan(&agent, &at); err != nil {
				rows.Close()
				return err
			}
			if at <= ns(now) {
				due = append(due, agent)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		offset := ses.ClockOffset + by
		if _, err := t.Exec(`UPDATE session SET clock_offset_ms = ? WHERE id = ?`, offset.Milliseconds(), sessionID); err != nil {
			return err
		}
		if err := t.delivering(func() error {
			ev := domain.ClockAdvancedEvent(by, offset, len(due))
			return t.insertEvent(sessionID, "", 0, ev.Kind, ev.Payload, now)
		}); err != nil {
			return err
		}
		for _, agent := range due {
			t.notifyWork(domain.WorkNotice{AgentID: agent, SessionID: sessionID})
		}
		out = domain.ClockAdvance{Offset: offset, Due: len(due)}
		return nil
	})
	return out, err
}

// delivering runs f, then the binder over what f wrote.
func (t *tx) delivering(f func() error) error {
	start, err := t.pos()
	if err != nil {
		return err
	}
	if err := f(); err != nil {
		return err
	}
	return t.deliver(start, "")
}

// addressable applies the address rule (domain.Holds, §7.3b) to an
// agent's message; a client's (no sender) passes, grants having judged it.
func (t *tx) addressable(from string, to *domain.Agent) error {
	if from == "" {
		return nil
	}
	sender, err := t.getAgent(from)
	if err != nil {
		return err
	}
	if sender == nil {
		return nil
	}
	if !domain.Holds(*sender, *to) {
		return domain.NotAddressable(from, domain.Address(to.ID))
	}
	return nil
}

// ---- claims ---------------------------------------------------------------

func (s *Store) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	var out domain.Claim
	var ok bool
	err := s.run(ctx, "ClaimAgent", func(t *tx) error {
		a, err := t.getAgent(agentID)
		if err != nil {
			return err
		}
		if a == nil {
			return domain.NotFound("agent", agentID)
		}
		if a.Status == domain.AgentParked {
			due, err := t.due(a.ID, now)
			if err != nil {
				return err
			}
			if domain.ParkHolds(*a, due) {
				return nil // a parked agent is claimed only to close or to come back
			}
		}
		out, ok, err = t.claim(a, node, ttl, now)
		return err
	})
	return out, ok, err
}

func (s *Store) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	var out []domain.Claim
	err := s.run(ctx, "ClaimDue", func(t *tx) error {
		cands, byID, err := t.dueCandidates(now)
		if err != nil {
			return err
		}
		for _, c := range cands {
			if limit > 0 && len(out) >= limit {
				break
			}
			cl, ok, err := t.claim(byID[c.AgentID], node, ttl, now)
			if err != nil {
				return err
			}
			if ok {
				out = append(out, cl)
			}
		}
		return nil
	})
	return out, err
}

// dueCandidatesWhere is the poll's candidates among the agents: a due
// message (message_pending_idx, named: left to cost the planner scans
// message_to_idx whole to feed the union) or an open turn (agent_open_turn).
const dueCandidatesWhere = `status <> 'closed' AND id IN (
	SELECT to_agent FROM message INDEXED BY message_pending_idx WHERE processed_at IS NULL AND deliver_at <= ?
	UNION ALL SELECT agent_id FROM agent_open_turn)`

// dueCandidates is what ClaimDue claims at now, in domain.ClaimDueOrder,
// and each candidate's agent.
func (t *tx) dueCandidates(now time.Time) ([]domain.DueCandidate, map[string]*domain.Agent, error) {
	// Candidates in domain.ClaimDueOrder: an unfinished turn first (an
	// agent whose lease expired mid-turn, its newest committed step not
	// final: due work even with an empty inbox), then by the oldest due
	// message, then by id. A parked agent is claimed only to close or to
	// come back (domain.ParkHolds), never because its turn is unfinished.
	// The candidates are the agents with a due message (message_pending_idx)
	// and the agents with an open turn (agent_open_turn): never every
	// agent (docs/tasks.md K-30).
	agents, err := t.agents(dueCandidatesWhere, ns(now))
	if err != nil {
		return nil, nil, err
	}
	var cands []domain.DueCandidate
	byID := map[string]*domain.Agent{}
	for _, a := range agents {
		if a.LeaseLive(now) {
			continue
		}
		due, err := t.due(a.ID, now)
		if err != nil {
			return nil, nil, err
		}
		if domain.ParkHolds(*a, due) {
			continue
		}
		unfinished, newestAt, err := t.newestStep(a)
		if err != nil {
			return nil, nil, err
		}
		// an open turn waits its backoff (domain.OpenTurnBackoff), the
		// newest step read by its key
		if unfinished && domain.OpenTurnWaits(*a, nil, newestAt, now) && domain.OpenTurnWaits(*a, due, newestAt, now) {
			continue
		}
		c := domain.DueCandidate{AgentID: a.ID, Unfinished: unfinished}
		if len(due) > 0 {
			c.Oldest = due[0].Seq
		} else if !unfinished {
			continue
		}
		cands = append(cands, c)
		byID[a.ID] = a
	}
	domain.ClaimDueOrder(cands)
	return cands, byID, nil
}

// claim is the shared claim logic.
func (t *tx) claim(a *domain.Agent, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	if !a.Claimable() {
		return domain.Claim{}, false, nil
	}
	if a.LeaseLive(now) && a.LeaseHolder != node {
		return domain.Claim{}, false, nil
	}
	stolenFrom := ""
	if a.LeaseHolder != "" && a.LeaseHolder != node {
		stolenFrom = a.LeaseHolder
	}
	resume, err := t.openTurn(a.ID)
	if err != nil {
		return domain.Claim{}, false, err
	}
	if len(resume) > 0 && domain.OpenTurnWaits(*a, nil, resume[len(resume)-1].CommittedAt, now) {
		due, err := t.due(a.ID, now)
		if err != nil {
			return domain.Claim{}, false, err
		}
		if domain.OpenTurnWaits(*a, due, resume[len(resume)-1].CommittedAt, now) {
			return domain.Claim{}, false, nil // an open turn waits its backoff (domain.OpenTurnBackoff)
		}
	}
	if len(resume) > 0 && a.Status != domain.AgentParked {
		// the previous holders never finished: a crash, counted toward
		// lifetime.maxRetries. A parked agent's unfinished turn is a cap's
		// stop, the kernel's hold, not a crash.
		a.FailedTurns++
	}
	a.Epoch++
	a.LeaseHolder = node
	exp := domain.LeaseEnd(now, ttl)
	a.LeaseExpiresAt = &exp
	if stolenFrom != "" {
		t.notifyEvict(domain.EvictNotice{AgentID: a.ID, NewEpoch: a.Epoch})
	}
	if err := t.saveAgent(a); err != nil {
		return domain.Claim{}, false, err
	}
	due, err := t.due(a.ID, now)
	if err != nil {
		return domain.Claim{}, false, err
	}
	return domain.Claim{Agent: *a, Due: due, Resume: resume}, true, nil
}

// unfinished reports whether the agent's newest committed step, whichever
// epoch committed it, is not final (a crashed turn, however many claims
// ago).
func (t *tx) unfinished(a *domain.Agent) (bool, error) {
	open, _, err := t.newestStep(a)
	return open, err
}

// newestStep is unfinished with the time that step committed: one key
// probe of turn_step.
func (t *tx) newestStep(a *domain.Agent) (bool, time.Time, error) {
	var final sql_null
	var at int64
	err := t.QueryRow(`SELECT final, committed_at FROM turn_step WHERE agent_id = ? ORDER BY epoch DESC, step DESC LIMIT 1`, a.ID).Scan(&final.v, &at)
	if isNoRows(err) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, err
	}
	return final.v == 0, fromNS(at), nil
}

type sql_null struct{ v int }

func (s *Store) RenewLeases(ctx context.Context, node string, agentIDs []string, ttl time.Duration, now time.Time) ([]string, error) {
	var renewed []string
	err := s.run(ctx, "RenewLeases", func(t *tx) error {
		for _, id := range agentIDs {
			res, err := t.Exec(`UPDATE agent SET lease_expires_at = ? WHERE id = ? AND lease_holder = ? AND status <> 'closed'`, ns(domain.LeaseEnd(now, ttl)), id, node)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				renewed = append(renewed, id)
			}
		}
		return nil
	})
	return renewed, err
}

func (s *Store) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	return s.run(ctx, "ReleaseLease", func(t *tx) error {
		a, err := t.getAgent(agentID)
		if err != nil {
			return err
		}
		if a == nil {
			return domain.NotFound("agent", agentID)
		}
		if a.Epoch != epoch {
			return domain.Conflict(domain.CodeStaleEpoch, fmt.Sprintf("epoch %d is stale; current is %d", epoch, a.Epoch))
		}
		_, err = t.Exec(`UPDATE agent SET lease_holder = '', lease_expires_at = NULL WHERE id = ?`, agentID)
		return err
	})
}

// ---- commit ---------------------------------------------------------------

func (s *Store) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if err := domain.CommitPlaced(c); err != nil {
		return err
	}
	if err := domain.CheckCommitShape(c); err != nil {
		return err
	}
	return s.run(ctx, "CommitStep", func(t *tx) error {
		a, err := t.getAgent(c.AgentID)
		if err != nil {
			return err
		}
		if a == nil {
			return domain.NotFound("agent", c.AgentID)
		}
		if a.Status == domain.AgentClosed {
			return domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", a.ID)).WithRetryable(false)
		}
		if a.Epoch != c.Epoch {
			return domain.Conflict(domain.CodeStaleEpoch, fmt.Sprintf("epoch %d is stale; current is %d", c.Epoch, a.Epoch))
		}
		// no claim behind the commit: epoch 0, or a released claim (the lease
		// holder is empty); a lapsed lease that names its holder is the runtime's
		if a.LeaseHolder == "" {
			return domain.Conflict(domain.CodeStaleEpoch, fmt.Sprintf("epoch %d has no claim behind it", c.Epoch))
		}
		prev, err := t.steps(a.ID, c.Epoch)
		if err != nil {
			return err
		}
		if len(prev) > 0 && prev[len(prev)-1].Final {
			return domain.Conflict(domain.CodeTurnFinal, "turn already committed its final step").WithRetryable(false)
		}
		if want := len(prev) + 1; c.Step != want {
			return domain.Conflict(domain.CodeStepOrder, fmt.Sprintf("expected step %d, got %d", want, c.Step)).WithRetryable(false)
		}
		// a stop's cut: nothing more of the epoch on the actor it parked
		if err := domain.CheckNotCut(*a, c.Step); err != nil {
			return err
		}
		// A park, a start or an unpark that lands on an agent a terminate
		// already moved to closing leaves it closing: the terminate wins
		// and its close turn still runs.
		if domain.TerminateOvertakes(a.Status, c.Out.Status) {
			c.Out.Status = ""
		}
		if c.Out.Status != "" && c.Out.Status != a.Status && !validTransition(a.Status, c.Out.Status) {
			return domain.Conflict(domain.CodeInvalidTransition, fmt.Sprintf("%s -> %s", a.Status, c.Out.Status)).WithRetryable(false)
		}
		// an end's targets (domain.EndSessionSend) are the session's rows as
		// this transaction reads them, not as the ending turn did
		expanded, err := domain.ExpandEndSession(*a, c.Epoch, c.Step, c.Out.Send, func() ([]domain.Agent, error) {
			rows, err := t.agents(`session_id = ?`, a.SessionID)
			out := make([]domain.Agent, 0, len(rows))
			for _, r := range rows {
				out = append(out, *r)
			}
			return out, err
		})
		if err != nil {
			return err
		}
		c.Out.Send = expanded
		sends := c.Sends()
		spawns := domain.SentSpawns(sends)
		if len(spawns) > 0 && domain.DepthOf(a.Path)+1 > domain.MaxTreeDepth {
			return domain.ErrTreeTooDeep(a.Path)
		}
		for _, sp := range spawns {
			if ok, err := t.agentExists(string(sp.To)); err != nil {
				return err
			} else if ok {
				return domain.New(domain.CodeDuplicate, fmt.Sprintf("agent %q already exists", sp.To))
			}
		}
		// A spawn's bindings (its binding to the parent, its own) target
		// the child and name agents of the session or spawns of this
		// commit, in either order; a subscription binds the agent itself
		// to a source it holds.
		spawnIDs := make(map[string]bool, len(spawns))
		for _, sp := range spawns {
			spawnIDs[string(sp.To)] = true
		}
		var binds []domain.Binding
		for _, sp := range spawns {
			binds = append(binds, domain.SpawnBinding(domain.Agent{ID: string(sp.To)}, *a, sp.Spawn))
			for _, b := range sp.Spawn.Bindings {
				b.Session, b.Target = a.SessionID, domain.BindingTarget{Actor: string(sp.To)}
				binds = append(binds, b)
			}
		}
		for _, b := range c.Out.Subscribe {
			b.Session = a.SessionID
			if err := domain.CheckSubscribe(*a, b, domain.WithSpawned(*a, c.Sends(), func(id string) (*domain.Agent, error) {
				x, err := t.getAgent(id)
				if err != nil || x == nil || x.SessionID != a.SessionID {
					return nil, err
				}
				return x, nil
			})); err != nil {
				return err
			}
			binds = append(binds, b)
		}
		if err := t.checkBindings(a.SessionID, binds, func(id string) bool { return spawnIDs[id] }); err != nil {
			return err
		}
		// The address rule (domain.CheckSends): every send to an address the
		// agent holds, every grant of one it holds.
		if err := domain.CheckSends(*a, sends, t.getAgent); err != nil {
			return err
		}
		// What it consumes: its own inbox's, due, not yet consumed.
		for _, seq := range c.Out.Consumed {
			var to string
			var deliverAt int64
			var processed sql_nullable
			err := t.QueryRow(`SELECT to_agent, deliver_at, processed_at FROM message WHERE seq = ?`, seq).Scan(&to, &deliverAt, &processed)
			switch {
			case isNoRows(err) || (err == nil && to != a.ID):
				return domain.NotConsumable(a.ID, seq, "it is not in its inbox")
			case err != nil:
				return err
			case processed.valid:
				return domain.NotConsumable(a.ID, seq, "it is consumed already")
			case fromNS(deliverAt).After(now):
				return domain.NotConsumable(a.ID, seq, "it is not due until "+fromNS(deliverAt).Format(time.RFC3339Nano))
			}
		}
		// What it withdraws (domain.CheckWithdrawal): its own messages to
		// itself; one consumed or withdrawn already, or an id the session
		// does not know, is nothing to withdraw.
		var withdraw []int64
		for _, wid := range domain.WithdrawIDs(c.Out.Withdraw) {
			rows, err := t.Query(`SELECT seq, from_agent, to_agent, processed_at FROM message WHERE session_id = ? AND message_id = ? ORDER BY seq`, a.SessionID, wid)
			if err != nil {
				return err
			}
			for rows.Next() {
				var m domain.Message
				var processed sql_nullable
				if err := rows.Scan(&m.Seq, &m.FromAgent, &m.ToAgent, &processed); err != nil {
					rows.Close()
					return err
				}
				m.ID = wid
				if processed.valid {
					pt := now
					m.ProcessedAt = &pt
				}
				ok, err := domain.CheckWithdrawal(a.ID, m)
				if err != nil {
					rows.Close()
					return err
				}
				if ok && !slices.Contains(withdraw, m.Seq) {
					withdraw = append(withdraw, m.Seq)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}

		// All checks passed: apply. Every row the agent owns takes the next
		// index of its own ledger with its position, in the order received
		// (what it consumed), recorded (the step), sent (what it sent, in the
		// order of its sends), so positions and indexes agree
		// (domain.ActorEntry). The head moves on the agent row, saved below
		// with the rest of it. What the kernel then does on its own (a
		// terminate's cascade over the child's descendants) takes none.
		own := func(entry string, pos int64) error {
			a.LedgerHead++
			_, err := t.Exec(`INSERT INTO actor_ledger (agent_id, idx, pos, entry, epoch, step) VALUES (?, ?, ?, ?, ?, ?)`,
				a.ID, a.LedgerHead, pos, entry, c.Epoch, c.Step)
			return err
		}
		start, err := t.pos()
		if err != nil {
			return err
		}
		for _, seq := range c.Out.Consumed {
			var kind string
			var processed sql_nullable
			err := t.QueryRow(`SELECT kind, processed_at FROM message WHERE seq = ? AND to_agent = ?`, seq, a.ID).Scan(&kind, &processed)
			if isNoRows(err) {
				continue
			}
			if err != nil {
				return err
			}
			if processed.valid {
				continue
			}
			pos, err := t.nextPos(a.SessionID)
			if err != nil {
				return err
			}
			if _, err := t.Exec(`UPDATE message SET processed_at = ?, processed_epoch = ?, processed_pos = ? WHERE seq = ?`, ns(now), c.Epoch, pos, seq); err != nil {
				return err
			}
			if err := own("processed", pos); err != nil {
				return err
			}
		}
		stepPos, err := t.nextPos(a.SessionID)
		if err != nil {
			return err
		}
		if err := own(domain.EntryStep, stepPos); err != nil {
			return err
		}
		for _, seq := range withdraw {
			var processed sql_nullable
			if err := t.QueryRow(`SELECT processed_at FROM message WHERE seq = ?`, seq).Scan(&processed); err != nil {
				return err
			}
			if processed.valid {
				continue // consumed by this same step
			}
			pos, err := t.nextPos(a.SessionID)
			if err != nil {
				return err
			}
			if _, err := t.Exec(`UPDATE message SET processed_at = ?, processed_epoch = ?, processed_pos = ?, withdrawn = 1 WHERE seq = ?`, ns(now), c.Epoch, pos, seq); err != nil {
				return err
			}
			if err := own(domain.EntryWithdrawn, pos); err != nil {
				return err
			}
		}
		if len(c.Out.State) > 0 {
			a.State = append(json.RawMessage(nil), c.Out.State...)
		}
		if c.Out.Projection != nil {
			a.Projection = append(json.RawMessage(nil), c.Out.Projection...)
		}
		// The meter (docs/2026-10-04-design-kernel.md §7): what the step adds goes on the
		// step row, the agent's own sums, every ancestor's subtree sums
		// (itself included) and the session's; the caps of each scope are
		// evaluated against the sums before and after, and what they reach
		// is written after the step's own sends (domain.Crossings,
		// domain.HoldSends). One writer at a time: the transaction is the
		// database's.
		added := c.Out.Committed()
		ses, ok, err := t.getSession(a.SessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", a.SessionID)
		}
		var ancestors []domain.Agent
		for _, id := range domain.AncestorIDs(*a) {
			x, err := t.getAgent(id)
			if err != nil {
				return err
			}
			if x != nil {
				ancestors = append(ancestors, *x)
			}
		}
		reached, stops := domain.Crossings(domain.MeterScopes(*a, ancestors, ses), added)
		status := c.Out.Status
		if status == "" {
			status = a.Status
		}
		tellTo := ""
		if entry, err := t.getAgent(ses.EntryAgent); err != nil {
			return err
		} else if entry != nil && entry.Status.Live() {
			tellTo = entry.ID
		}
		capSends, held := domain.HoldSends(reached, stops, status, c.Step, tellTo)
		sends = append(sends, capSends...)
		if held {
			c.Out.Status = domain.AgentParked
		}
		a.Meter, a.Subtree = a.Meter.Plus(added), a.Subtree.Plus(added)
		for _, x := range ancestors {
			if _, err := t.Exec(`UPDATE agent SET subtree = ? WHERE id = ?`, meterText(x.Subtree.Plus(added)), x.ID); err != nil {
				return err
			}
		}
		// the step's number among its session's: the counter before this
		// commit, plus one (a step's own meter never names steps,
		// domain.CheckCommitShape; one writer at a time: the transaction)
		sessionStep := ses.Meter.Get(domain.CounterSteps) + 1
		sesMeter := ses.Meter.Plus(added)
		if _, err := t.Exec(`UPDATE session SET meter = ? WHERE id = ?`, meterText(sesMeter), a.SessionID); err != nil {
			return err
		}
		a.LastSessionStep = sessionStep
		processed := c.Out.Consumed
		if processed == nil {
			processed = []int64{}
		}
		ref, err := t.putBlob(c.Out.Recorded)
		if err != nil {
			return err
		}
		if _, err := t.Exec(stepInsert,
			a.ID, c.Epoch, c.Step, stepPos, sessionStep, ref, mustJSON(processed), meterText(added), boolInt(c.Out.Done), ns(now), notesText(c.Out.Notes), jsonText(c.Out.Projection)); err != nil {
			return err
		}
		// the step is the agent's newest (its epoch fenced above): its turn
		// is open until a final step
		openTurn := `INSERT OR IGNORE INTO agent_open_turn (agent_id) VALUES (?)`
		if c.Out.Done {
			openTurn = `DELETE FROM agent_open_turn WHERE agent_id = ?`
		}
		if _, err := t.Exec(openTurn, a.ID); err != nil {
			return err
		}
		var terminated []*domain.Agent
		for i, x := range sends {
			switch {
			case x.Spawn != nil:
				child := x.Spawn.Agent
				child.ID, child.SessionID, child.ParentID, child.Granted = string(x.To), a.SessionID, a.ID, x.Grant
				if child.Status == "" {
					child.Status = domain.AgentInitializing
				}
				child.Path = a.Path + "/" + child.ID
				child.Meter, child.Subtree = nil, nil
				child.SpawnedSessionStep, child.LastSessionStep = sessionStep, 0
				child.InitialProjection = child.Projection
				if err := t.insertAgent(child); err != nil {
					return err
				}
				pos, err := t.insertEventAt(a.SessionID, a.ID, c.Epoch, domain.LedgerEventSpawn, spawnEventPayload(child), now)
				if err != nil {
					return err
				}
				if err := own(domain.EntryEvent, pos); err != nil {
					return err
				}
				seq, err := t.insertMessage(domain.SendMessage(*a, c.Epoch, c.Step, i, x, now), now)
				if err != nil {
					return err
				}
				if err := own("message", seq); err != nil {
					return err
				}
				t.notifyWork(domain.WorkNotice{AgentID: child.ID, SessionID: child.SessionID, NodeHint: c.Node})
			case x.To.IsActor():
				m := domain.SendMessage(*a, c.Epoch, c.Step, i, x, now)
				to, err := t.getAgent(m.ToAgent)
				if err != nil {
					return err
				}
				if to != nil && (to.Status == domain.AgentClosed || to.Status == domain.AgentClosing) {
					// never claimed again, or closing (its close would
					// consume it unread): not stored for it; the sender
					// hears of it in this write (domain.Bounces), a row of
					// the kernel's
					if domain.BouncesTo(m, a) {
						if _, err := t.insertMessage(domain.BounceOf(m, *to, domain.UndeliverableClosed, now), now); err != nil {
							return err
						}
						t.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: c.Node})
					}
					continue
				}
				seq, err := t.insertMessage(m, now)
				if err != nil {
					return err
				}
				if err := own("message", seq); err != nil {
					return err
				}
				if !m.DeliverAt.After(now) && !x.IsTerminate(a.ID) {
					t.notifyWork(domain.WorkNotice{AgentID: m.ToAgent, SessionID: m.SessionID, NodeHint: c.Node})
				}
			case x.To.IsOutside():
				pos, err := t.nextPos(a.SessionID)
				if err != nil {
					return err
				}
				e := domain.OutboxEvent{AgentID: x.To.OutsideActor(a.ID), Epoch: c.Epoch, Pos: pos, Kind: x.Type,
					Payload: x.Body, TraceContext: x.Trace, CreatedAt: now, For: x.For, Speaker: x.Speaker}
				if e.AgentID != a.ID {
					root, err := t.getAgent(e.AgentID)
					if err != nil {
						return err
					}
					e.Epoch = root.Epoch // a root's stream, at its epoch (the supervisor's reply, §7.8)
				}
				if err := t.insertOutbox(e); err != nil {
					return err
				}
				if err := own("outbox", pos); err != nil {
					return err
				}
			default: // ToNoOne
				pos, err := t.insertEventAt(a.SessionID, a.ID, c.Epoch, x.Type, x.Body, now)
				if err != nil {
					return err
				}
				if err := own(domain.EntryEvent, pos); err != nil {
					return err
				}
			}
		}
		if c.Out.Done {
			a.TurnCount++
			a.FailedTurns = 0
			a.FinalEpoch = c.Epoch
			last := now
			a.LastTurnAt = &last
			// the release that last wrote the state (model.md §6)
			if err := t.QueryRow(`SELECT release_version FROM session WHERE id = ?`, a.SessionID).Scan(&a.StateRelease); err != nil {
				return err
			}
		}
		// Once every row of the step is written (every child it spawns
		// among them): the grants join their recipients' sets, in the order
		// sent; a terminate to a child is the child's terminate, and the
		// kernel closes it and its descendants (§7.6) once the agent row is
		// saved, after the step's rows. A terminate to one already closing
		// or closed is not delivered, but its live descendants still close.
		for _, x := range sends {
			if x.Spawn != nil || !x.To.IsActor() {
				continue
			}
			to, err := t.getAgent(string(x.To))
			if err != nil {
				return err
			}
			if to == nil {
				continue
			}
			if to.Status == domain.AgentClosed || to.Status == domain.AgentClosing {
				if domain.Terminates(*a, *to, x) {
					terminated = append(terminated, to)
				}
				continue // not delivered: its grants with it
			}
			if len(x.Grant) > 0 {
				granted := &to.Granted
				if to.ID == a.ID {
					granted = &a.Granted
				}
				for _, g := range x.Grant {
					if !slices.Contains(*granted, g) {
						*granted = append(*granted, g)
					}
				}
				if to.ID != a.ID {
					if _, err := t.Exec(`UPDATE agent SET granted = ? WHERE id = ?`, mustJSON(to.Granted), to.ID); err != nil {
						return err
					}
				}
			}
			switch {
			case domain.Terminates(*a, *to, x):
				terminated = append(terminated, to)
			case x.IsTerminate(a.ID):
				t.notifyWork(domain.WorkNotice{AgentID: to.ID, SessionID: to.SessionID, NodeHint: c.Node})
			}
		}
		if err := t.saveAgent(a); err != nil {
			return err
		}
		var closed []string // the actors this commit closes by a terminate (domain.NoteClosed)
		seenTarget := map[string]bool{}
		for _, to := range terminated {
			if seenTarget[to.ID] {
				continue // a second terminate to the same actor closes nothing more (memory's and Postgres's walk skip it: it is closing already)
			}
			seenTarget[to.ID] = true
			ids, err := t.terminateBy(to, now)
			if err != nil {
				return err
			}
			closed = append(closed, ids...)
		}
		// A closing agent's spawns are born closing: the terminate closing
		// it reaches them too (a turn the terminate overtook may still spawn).
		if a.Status == domain.AgentClosing {
			for _, x := range domain.SentSpawns(sends) {
				child, err := t.getAgent(string(x.To))
				if err != nil {
					return err
				}
				if child != nil && child.Status == domain.AgentInitializing {
					if err := t.transition(child, domain.AgentClosing, now, domain.EndReasonTerminated); err != nil {
						return err
					}
					closed = append(closed, child.ID)
				}
			}
		}
		if len(c.Out.Labels) > 0 {
			ses, _, err := t.getSession(a.SessionID)
			if err != nil {
				return err
			}
			if ses.Labels == nil {
				ses.Labels = map[string]string{}
			}
			for k, v := range c.Out.Labels {
				ses.Labels[k] = v
			}
			if _, err := t.Exec(`UPDATE session SET labels = ? WHERE id = ?`, mustJSON(ses.Labels), a.SessionID); err != nil {
				return err
			}
		}
		if c.Out.Status != "" && c.Out.Status != a.Status {
			// the row may have changed under a terminate above: re-read
			cur, err := t.getAgent(a.ID)
			if err != nil {
				return err
			}
			prior := cur.Status
			switch {
			case cur.Status == c.Out.Status:
			case c.Out.Status == domain.AgentClosing && domain.TerminatesItself(a.ID, sends):
				// its own terminate, sent with this step, is the one its
				// final turn reads: the kernel adds none
				cur.Status = domain.AgentClosing
				if err := t.saveAgent(cur); err != nil {
					return err
				}
				t.notifyWork(domain.WorkNotice{AgentID: cur.ID, SessionID: cur.SessionID, NodeHint: cur.LeaseHolder})
			default:
				// a root's closing step is where it closes (Agent.ClosedPos)
				if err := t.transitionAt(cur, c.Out.Status, now, domain.EndReasonTerminated, stepPos); err != nil {
					return err
				}
			}
			if cur.Status == domain.AgentClosing && prior != domain.AgentClosing {
				// an actor's own close ends its live descendants in the
				// same commit, after its own transition, as a terminate
				// does (the walk reads the children by their parent)
				ids, err := t.endSubtree(cur, now)
				if err != nil {
					return err
				}
				closed = append(closed, ids...)
			}
		}
		if len(closed) > 0 {
			// the step says what it closed, last among its notes
			if _, err := t.Exec(`UPDATE turn_step SET notes = ? WHERE (agent_id, epoch, step) = (?, ?, ?)`,
				notesText(domain.WithClosed(c.Out.Notes, closed)), a.ID, c.Epoch, c.Step); err != nil {
				return err
			}
		}
		// the binder over everything the commit wrote; then the bindings,
		// after every spawn row, so a sibling reference resolves
		if err := t.deliver(start, c.Node); err != nil {
			return err
		}
		for _, b := range binds {
			if err := t.addBinding(b, c.Node); err != nil {
				return err
			}
		}
		return nil
	})
}

type sql_nullable struct{ valid bool }

func (n *sql_nullable) Scan(v any) error {
	n.valid = v != nil
	return nil
}

func validTransition(from, to domain.AgentStatus) bool { return domain.ValidAgentTransition(from, to) }

// transition applies a status change and its side effects to a stored row.
func (t *tx) transition(a *domain.Agent, to domain.AgentStatus, now time.Time, reason string) error {
	return t.transitionAt(a, to, now, reason, 0)
}

// transitionAt is transition with where a close is (Agent.ClosedPos): a
// child's close is its child_event row; a root's is at (the closing step's
// row) when there is one, else the next position, taken for itself.
func (t *tx) transitionAt(a *domain.Agent, to domain.AgentStatus, now time.Time, reason string, at int64) error {
	a.Status = to
	switch to {
	case domain.AgentClosing:
		if err := t.saveAgent(a); err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]string{"reason": reason})
		pos, err := t.pos()
		if err != nil {
			return err
		}
		if _, err := t.insertMessage(domain.Message{
			ID: fmt.Sprintf("terminate-%s-%d", a.ID, pos+1), SessionID: a.SessionID,
			ToAgent: a.ID, FromAgent: a.ID, Kind: domain.KindTerminate, Payload: payload,
			DeliverAt: now, CreatedAt: now,
		}, now); err != nil {
			return err
		}
		t.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: a.LeaseHolder})
	case domain.AgentClosed:
		a.LeaseHolder = ""
		a.LeaseExpiresAt = nil
		closed := now
		a.ClosedAt = &closed
		a.ClosedPos = at
		if a.ParentID != "" || at <= 0 {
			pos, err := t.nextPos(a.SessionID)
			if err != nil {
				return err
			}
			a.ClosedPos = pos
		}
		if err := t.saveAgent(a); err != nil {
			return err
		}
		unread, err := t.messages(`to_agent = ? AND processed_at IS NULL`, a.ID)
		if err != nil {
			return err
		}
		// inbox arriving during closing is ledger-only: mark everything processed
		if _, err := t.Exec(`UPDATE message SET processed_at = ?, processed_epoch = ? WHERE to_agent = ? AND processed_at IS NULL`, ns(now), a.Epoch, a.ID); err != nil {
			return err
		}
		// the child publishes its close in the same write (§7.3a): its spawn
		// binding delivers it to the parent
		if a.ParentID != "" {
			if _, err := t.Exec(`INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				a.ClosedPos, a.SessionID, a.ID, a.Epoch, string(domain.KindChildEvent),
				jsonText(domain.ChildEventPayload(*a, domain.ChildEvent{Event: domain.ChildEventClosed})), ns(now)); err != nil {
				return err
			}
		}
		// what another actor sent it and it never read goes back to its
		// sender (domain.Bounces), after the close's own row, in the order
		// received
		for _, m := range unread {
			if !domain.Bounces(*m) {
				continue
			}
			sender, err := t.getAgent(m.FromAgent)
			if err != nil {
				return err
			}
			if !domain.BouncesTo(*m, sender) {
				continue
			}
			if _, err := t.insertMessage(domain.BounceOf(*m, *a, domain.UndeliverableClosed, now), now); err != nil {
				return err
			}
			t.notifyWork(domain.WorkNotice{AgentID: sender.ID, SessionID: sender.SessionID, NodeHint: sender.LeaseHolder})
		}
		return t.maybeCloseSession(a.SessionID, now)
	default:
		return t.saveAgent(a)
	}
	return nil
}

func (t *tx) maybeCloseSession(sessionID string, now time.Time) error {
	ses, ok, err := t.getSession(sessionID)
	if err != nil || !ok || ses.Status == domain.SessionClosed {
		return err
	}
	var alive int
	if err := t.QueryRow(`SELECT count(*) FROM agent WHERE session_id = ? AND status <> 'closed'`, sessionID).Scan(&alive); err != nil {
		return err
	}
	if alive > 0 {
		return nil
	}
	if _, err := t.Exec(`UPDATE session SET status = 'closed', closed_at = ? WHERE id = ?`, ns(now), sessionID); err != nil {
		return err
	}
	if err := t.owe(ses, domain.ModuleSessionClosed, nil); err != nil {
		return err
	}
	if err := t.oweSuccessor(ses); err != nil {
		return err
	}
	if err := t.recordOutcome(&ses, now); err != nil {
		return err
	}
	return t.keepOutcome(sessionID)
}

// keepOutcome writes the outcome of the session's last outcome event (a
// hook's, or the close's own) on its row (domain.Session.Outcome), in the
// write that closes it. No event, no outcome.
func (t *tx) keepOutcome(sessionID string) error {
	payloads, err := t.outcomePayloads(sessionID)
	if err != nil || len(payloads) == 0 {
		return err
	}
	o, ok := domain.OutcomeFromPayload(payloads[len(payloads)-1])
	if !ok {
		return nil
	}
	_, err = t.Exec(`UPDATE session SET outcome = ? WHERE id = ?`, mustJSON(o), sessionID)
	return err
}

// outcomePayloads are the payloads of the session's outcome events, in
// ledger order, read as the session reads them (a fork's re-keyed).
func (t *tx) outcomePayloads(sessionID string) ([]json.RawMessage, error) {
	rows, err := t.Query(`SELECT e.payload, e.rekey FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = ? AND e.kind = ? ORDER BY e.pos`,
		sessionID, domain.KindOutcome)
	if err != nil {
		return nil, err
	}
	var payloads []json.RawMessage
	for rows.Next() {
		var payload, rekey sql.NullString
		if err := rows.Scan(&payload, &rekey); err != nil {
			rows.Close()
			return nil, err
		}
		p, err := rekeyed(rawOf(payload), rekey)
		if err != nil {
			rows.Close()
			return nil, err
		}
		payloads = append(payloads, p)
	}
	rows.Close()
	return payloads, rows.Err()
}

// oweSuccessor writes the successor's open the close of ses owes when a
// root ended it naming one (domain.SuccessorCallOf), in the close's write.
func (t *tx) oweSuccessor(ses domain.Session) error {
	payloads, err := t.outcomePayloads(ses.ID)
	if err != nil {
		return err
	}
	var c domain.LifecycleCall
	ok := false
	for _, p := range payloads {
		if c, ok = domain.SuccessorCallOf(ses, p); ok {
			break
		}
	}
	if !ok {
		return nil
	}
	_, err = t.Exec(`INSERT INTO lifecycle_call (session_id, app, partition, revision, module_name, call_name, successor) VALUES (?, ?, ?, ?, '', ?, ?)`,
		c.Session, c.App, c.Partition, c.Revision, c.Call, string(c.Successor))
	return err
}

// recordOutcome derives the session's outcome event at close when no hook
// staged one (§7.5a): the entry root's first terminate reason says why it
// ended; an entry root closed without one was killed.
func (t *tx) recordOutcome(ses *domain.Session, now time.Time) error {
	var n int
	if err := t.QueryRow(`SELECT count(*) FROM outbox_event e JOIN agent a ON a.id = e.agent_id WHERE a.session_id = ? AND e.kind = ?`, ses.ID, domain.KindOutcome).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	var entry *domain.Agent
	if ses.EntryAgent != "" {
		a, err := t.getAgent(ses.EntryAgent)
		if err != nil {
			return err
		}
		entry = a
	}
	if entry == nil {
		roots, err := t.agents(`session_id = ? AND parent_id = ''`, ses.ID)
		if err != nil {
			return err
		}
		if len(roots) == 0 {
			return nil
		}
		entry = roots[0]
	}
	reason := domain.EndReasonCrashed
	var payload sql_string
	err := t.QueryRow(`SELECT coalesce(payload, '') FROM message WHERE to_agent = ? AND kind = 'terminate' ORDER BY seq LIMIT 1`, entry.ID).Scan(&payload.v)
	if err != nil && !isNoRows(err) {
		return err
	}
	if err == nil {
		var p struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal([]byte(payload.v), &p)
		if p.Reason != "" {
			reason = p.Reason
		}
	}
	pos, err := t.nextPos(ses.ID)
	if err != nil {
		return err
	}
	payloadJSON, _ := json.Marshal(domain.Outcome{Status: domain.OutcomeStatusFor(reason), EndReason: reason})
	return t.insertOutbox(domain.OutboxEvent{AgentID: entry.ID, Epoch: entry.Epoch, Pos: pos, Kind: domain.KindOutcome, Payload: payloadJSON, CreatedAt: now})
}

type sql_string struct{ v string }

func (s *Store) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	var out []domain.TurnStep
	err := s.run(ctx, "LoadSteps", func(t *tx) error {
		if ok, err := t.agentExists(agentID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("agent", agentID)
		}
		var err error
		out, err = t.steps(agentID, epoch)
		return err
	})
	return out, err
}

// ---- teardown -------------------------------------------------------------

func (s *Store) TerminateSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	var n int
	err := s.run(ctx, "TerminateSubtree", func(t *tx) error {
		root, err := t.getAgent(rootID)
		if err != nil {
			return err
		}
		if root == nil {
			return domain.NotFound("agent", rootID)
		}
		return t.delivering(func() error {
			n, err = t.terminateSubtree(root, now, domain.EndReasonTerminated)
			return err
		})
	})
	return n, err
}

// terminateSubtree closes root and its descendants top-down; reason goes on
// each terminate message.
// terminateBy closes the actor a commit sent a terminate (§7.6): that
// message is its terminate, so it gets none of its own; its live
// descendants close as TerminateSubtree closes them, by the kernel, with
// rows of the store's own.
func (t *tx) terminateBy(to *domain.Agent, now time.Time) (closed []string, err error) {
	agents, err := t.subtree(to)
	if err != nil {
		return nil, err
	}
	for _, x := range agents {
		switch {
		case !x.Status.Live():
		case x.ID == to.ID:
			x.Status = domain.AgentClosing
			if err := t.saveAgent(x); err != nil {
				return closed, err
			}
			t.notifyWork(domain.WorkNotice{AgentID: x.ID, SessionID: x.SessionID, NodeHint: x.LeaseHolder})
			closed = append(closed, x.ID)
		default:
			if err := t.transition(x, domain.AgentClosing, now, domain.EndReasonTerminated); err != nil {
				return closed, err
			}
			closed = append(closed, x.ID)
		}
	}
	return closed, nil
}

// endSubtree ends the live descendants of a, which this commit moved to
// closing: each moves to closing with the kernel's terminate, parents
// first, level by level, oldest first, as terminateBy closes the
// descendants of a child a commit terminated. An actor with no child reads
// one index probe and writes nothing. It returns the ids it closed.
func (t *tx) endSubtree(a *domain.Agent, now time.Time) (closed []string, err error) {
	agents, err := t.subtree(a)
	if err != nil {
		return nil, err
	}
	for _, x := range agents {
		if x.ID != a.ID && x.Status.Live() {
			if err := t.transition(x, domain.AgentClosing, now, domain.EndReasonTerminated); err != nil {
				return closed, err
			}
			closed = append(closed, x.ID)
		}
	}
	return closed, nil
}

func (t *tx) terminateSubtree(root *domain.Agent, now time.Time, reason string) (int, error) {
	agents, err := t.subtree(root)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range agents {
		if a.Status.Live() {
			if err := t.transition(a, domain.AgentClosing, now, reason); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

func (s *Store) TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error) {
	var n int
	err := s.run(ctx, "TerminateSession", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", sessionID)
		}
		if ses.Status == domain.SessionArchived {
			return domain.ErrSessionArchived(ses.ID)
		}
		if ses.Status == domain.SessionRunning {
			if _, err := t.Exec(`UPDATE session SET status = 'closing' WHERE id = ?`, sessionID); err != nil {
				return err
			}
		}
		roots, err := t.agents(`session_id = ? AND parent_id = ''`, sessionID)
		if err != nil {
			return err
		}
		return t.delivering(func() error {
			for _, a := range roots {
				k, err := t.terminateSubtree(a, now, domain.EndReasonClosedByClient)
				if err != nil {
					return err
				}
				n += k
			}
			return t.maybeCloseSession(sessionID, now)
		})
	})
	return n, err
}

// DeleteSession implements domain.Sessions: one transaction removes every
// row the session owns, child tables first.
func (s *Store) DeleteSession(ctx context.Context, sessionID string) (bool, error) {
	deleted := false
	err := s.run(ctx, "DeleteSession", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil || !ok {
			return err
		}
		if ses.Status != domain.SessionClosed && ses.Status != domain.SessionArchived {
			return domain.SessionOpen(sessionID, ses.Status)
		}
		if err := t.removeRows(sessionID); err != nil {
			return err
		}
		for _, stmt := range []string{`DELETE FROM session_subject WHERE session_id = ?`, `DELETE FROM session WHERE id = ?`} {
			if _, err := t.Exec(stmt, sessionID); err != nil {
				return err
			}
		}
		deleted = true
		if err := t.owe(ses, domain.ModuleSessionDeleted, nil); err != nil {
			return err
		}
		return t.oweCalls([]domain.LifecycleCall{domain.PurgedCallOf(ses)})
	})
	return deleted, err
}

// ArchiveSession implements domain.Sessions: in one transaction, the rows
// go as DeleteSession removes them and the row stays, archived.
func (s *Store) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	return s.run(ctx, "ArchiveSession", func(t *tx) error {
		ses, ok, err := t.getSession(sessionID)
		if err != nil {
			return err
		}
		if !ok {
			return domain.NotFound("session", sessionID)
		}
		if ses.Status == domain.SessionArchived {
			if ses.Archive != nil && ses.Archive.Ref == rec.Ref {
				return nil
			}
			return domain.ErrSessionArchived(sessionID)
		}
		if ses.Status != domain.SessionClosed {
			return domain.SessionOpen(sessionID, ses.Status)
		}
		head, err := t.head(sessionID)
		if err != nil {
			return err
		}
		if head != rec.Head {
			return domain.ArchiveStale(sessionID, rec.Head, head)
		}
		if err := t.removeRows(sessionID); err != nil {
			return err
		}
		rec.At = rec.At.UTC()
		if _, err := t.Exec(`UPDATE session SET status = 'archived', archive = ?, archived_at = ? WHERE id = ?`, mustJSON(rec), ns(rec.At), sessionID); err != nil {
			return err
		}
		return t.owe(ses, domain.ModuleSessionDeleted, nil)
	})
}

// removeRows removes every row the session owns but its own row (and its
// participants' index, which its row keeps), and every ledger blob its
// steps and outbox rows named that no remaining row names (the garbage
// rule, bounded to the departing rows' refs).
func (t *tx) removeRows(sessionID string) error {
	{
		agents := `SELECT id FROM agent WHERE session_id = ?`
		if _, err := t.Exec(`CREATE TEMP TABLE IF NOT EXISTS gone_blob (sha TEXT PRIMARY KEY) WITHOUT ROWID`); err != nil {
			return err
		}
		for _, stmt := range []string{
			`DELETE FROM gone_blob`,
			`INSERT OR IGNORE INTO gone_blob (sha)
				SELECT entries_ref FROM turn_step WHERE session_id = ?1 AND entries_ref IS NOT NULL
				UNION SELECT payload_ref FROM outbox_event WHERE session_id = ?1 AND payload_ref IS NOT NULL`,
			// what a fork recorded of its rows' origin, by the rows' positions
			`DELETE FROM ledger_origin WHERE pos IN (
				SELECT seq FROM message WHERE session_id = ?1
				UNION SELECT processed_pos FROM message WHERE session_id = ?1 AND processed_pos > 0
				UNION SELECT pos FROM ledger_event WHERE session_id = ?1
				UNION SELECT pos FROM outbox_event WHERE session_id = ?1
				UNION SELECT pos FROM turn_step WHERE session_id = ?1)`,
			`DELETE FROM actor_ledger WHERE agent_id IN (` + agents + `)`,
			`DELETE FROM turn_step WHERE session_id = ?`,
			`DELETE FROM agent_open_turn WHERE agent_id IN (` + agents + `)`,
			`DELETE FROM outbox_event WHERE session_id = ?`,
			`DELETE FROM message WHERE session_id = ?`,
			`DELETE FROM ledger_event WHERE session_id = ?`,
			`DELETE FROM binding WHERE session_id = ?`,
			`DELETE FROM agent WHERE session_id = ?`,
			`DELETE FROM write_end WHERE session_id = ?`,
			`DELETE FROM ledger_blob WHERE sha IN (SELECT g.sha FROM gone_blob g
				WHERE NOT EXISTS (SELECT 1 FROM turn_step t WHERE t.entries_ref = g.sha)
				  AND NOT EXISTS (SELECT 1 FROM outbox_event o WHERE o.payload_ref = g.sha))`,
			`DELETE FROM gone_blob`,
		} {
			var args []any
			if strings.Contains(stmt, "?") {
				args = []any{sessionID}
			}
			if _, err := t.Exec(stmt, args...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) KillSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	var n int
	err := s.run(ctx, "KillSubtree", func(t *tx) error {
		root, err := t.getAgent(rootID)
		if err != nil {
			return err
		}
		if root == nil {
			return domain.NotFound("agent", rootID)
		}
		agents, err := t.subtree(root)
		if err != nil {
			return err
		}
		return t.delivering(func() error {
			for _, a := range agents {
				if a.Status == domain.AgentClosed {
					continue
				}
				a.Epoch++
				if err := t.transition(a, domain.AgentClosed, now, domain.EndReasonCrashed); err != nil {
					return err
				}
				t.notifyEvict(domain.EvictNotice{AgentID: a.ID, NewEpoch: a.Epoch})
				n++
			}
			return nil
		})
	})
	return n, err
}

func (s *Store) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	res := domain.SweepResult{}
	err := s.run(ctx, "Sweep", func(t *tx) error {
		due, err := t.sweepDue(now)
		if err != nil {
			return err
		}
		return t.delivering(func() error { return t.sweep(due, now, &res) })
	})
	return res, err
}

// sweepQuery is a statement of the lifetime sweep and its arguments.
type sweepQuery struct {
	SQL  string
	Args []any
}

// sweepQueries are the lifetime sweep's two reads of the live actors at
// now: those past their lifetime, and those idle past their limit that are
// not past their lifetime (one past both is the first's, closed for its
// lifetime), each oldest first. Two statements, not one with an OR, so
// that each hands the loop only the actors it will close; neither is
// served by an index (a scan of the table's rows in proportion to the live
// actors, which the store does not index), and the status test leaves the
// closed ones.
func sweepQueries(now time.Time) (lifetime, idle sweepQuery) {
	n := ns(now)
	return sweepQuery{`SELECT id, created_at FROM agent WHERE status IN ('initializing', 'running', 'parked') AND max_lifetime_at <= ?
			ORDER BY created_at, id`, []any{n}},
		sweepQuery{`SELECT id, created_at FROM agent WHERE status IN ('initializing', 'running', 'parked') AND max_lifetime_at > ?
			AND idle_nanos > 0 AND coalesce(last_turn_at, created_at) + idle_nanos <= ? ORDER BY created_at, id`, []any{n, n}}
}

// sweepDue is the actors the sweep closes at now, oldest first by creation
// and id across both reads, each with the reason it is closed for.
type sweepDue struct {
	id, reason string
	created    int64
}

func (t *tx) sweepDue(now time.Time) ([]sweepDue, error) {
	life, idle := sweepQueries(now)
	read := func(q sweepQuery, reason string) ([]sweepDue, error) {
		rows, err := t.Query(q.SQL, q.Args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []sweepDue
		for rows.Next() {
			d := sweepDue{reason: reason}
			if err := rows.Scan(&d.id, &d.created); err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		return out, rows.Err()
	}
	byLife, err := read(life, domain.EndReasonMaxLifetime)
	if err != nil {
		return nil, err
	}
	byIdle, err := read(idle, domain.EndReasonIdle)
	if err != nil {
		return nil, err
	}
	// one walk: both lists are in (created_at, id) order, merged in it
	out := make([]sweepDue, 0, len(byLife)+len(byIdle))
	for len(byLife) > 0 || len(byIdle) > 0 {
		switch {
		case len(byIdle) == 0 || (len(byLife) > 0 && (byLife[0].created < byIdle[0].created || (byLife[0].created == byIdle[0].created && byLife[0].id < byIdle[0].id))):
			out = append(out, byLife[0])
			byLife = byLife[1:]
		default:
			out = append(out, byIdle[0])
			byIdle = byIdle[1:]
		}
	}
	return out, nil
}

// sweep terminates the actors past their lifetime or idle.
func (t *tx) sweep(due []sweepDue, now time.Time, res *domain.SweepResult) error {
	for _, d := range due {
		// re-read: an earlier subtree in this sweep may have closed it
		cur, err := t.getAgent(d.id)
		if err != nil {
			return err
		}
		if cur == nil || !cur.Status.Live() {
			continue
		}
		k, err := t.terminateSubtree(cur, now, d.reason)
		if err != nil {
			return err
		}
		res.Terminated += k
	}
	return nil
}

// ---- observation ----------------------------------------------------------

func (s *Store) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	var out []domain.LedgerEntry
	err := s.run(ctx, "LedgerSince", func(t *tx) error {
		var err error
		out, err = t.ledgerSince(sessionID, afterPos, limit)
		return err
	})
	return out, err
}

// ledgerSince's message and outbox reads' conditions, each of two seeks (an
// OR, or a database-wide range of positions with the session's actors
// filtered after, visits rows it does not return: docs/bugs.md K-79; their
// plans are read by TestTheLedgerReadPastAHeadVisitsOnlyWhatItReturns): the
// messages past the head by seq, with those consumed past it by
// message_session_pos_idx (its own condition, processed_pos > 0, named so
// the partial index serves it); the outbox rows past the head of the session
// by outbox_session_pos_idx, named so that no planner statistics turn it to
// the positions of every session. Arguments: the session, the head, the
// session, the head; of the outbox's, the session and the head.
const (
	ledgerMessagesWhere = `seq IN (SELECT seq FROM message WHERE session_id = ? AND seq > ?
		UNION SELECT seq FROM message WHERE session_id = ? AND processed_pos > ? AND processed_pos > 0)`
	ledgerOutboxWhere = `pos IN (SELECT pos FROM outbox_event INDEXED BY outbox_session_pos_idx WHERE session_id = ? AND pos > ?)`
)

// The limited reads of ledgerSince (docs/tasks.md K-81): a page of limit
// entries needs of each source at most its first limit rows past the head, so
// each is read in its own position order with a LIMIT, from the index that
// holds that order (no sort: a LIMIT over a sort reads every row; their plans
// are read by TestTheLimitedLedgerReadsUseTheirIndexes). A message is two
// halves, by seq and by processed_pos, a row of either half reaching its
// other entry when it has one (UNION ALL: an IN names a row once, and a UNION
// would sort what the indexes have in order); the outbox rows and the steps
// by their session's index, one seek a session whatever its width
// (docs/bugs.md K-82). Arguments of the messages' condition: the session, the
// head and the limit, twice; of the others, the session, the head and the
// limit.
const (
	ledgerMessagesLimitedWhere = `seq IN (SELECT seq FROM (SELECT seq FROM message INDEXED BY message_session_idx WHERE session_id = ? AND seq > ? ORDER BY seq LIMIT ?)
		UNION ALL SELECT seq FROM (SELECT seq FROM message INDEXED BY message_session_pos_idx WHERE session_id = ? AND processed_pos > ? AND processed_pos > 0 ORDER BY processed_pos LIMIT ?))`
	ledgerOutboxLimitedWhere = `pos IN (SELECT pos FROM outbox_event INDEXED BY outbox_session_pos_idx WHERE session_id = ? AND pos > ? ORDER BY pos LIMIT ?)`
	ledgerEventsLimitedQuery = eventRowsSelect + ` INDEXED BY ledger_event_session_idx WHERE session_id = ? AND pos > ? ORDER BY pos LIMIT ?`
	ledgerStepsLimitedQuery  = `SELECT ` + stepCols + ` FROM turn_step_read WHERE session_id = ? AND pos > ? ORDER BY pos LIMIT ?`
)

// ledgerSince is LedgerSince's read, in t.
func (t *tx) ledgerSince(sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	var out []domain.LedgerEntry
	err := func() error {
		var msgs []*domain.Message
		var outbox []domain.OutboxEvent
		var events, steps []domain.LedgerEntry
		var err error
		if limit > 0 {
			if msgs, outbox, events, steps, err = t.ledgerRowsLimited(sessionID, afterPos, limit); err != nil {
				return err
			}
		} else {
			if msgs, err = t.messages(ledgerMessagesWhere, sessionID, afterPos, sessionID, afterPos); err != nil {
				return err
			}
			if outbox, err = t.outboxRows(ledgerOutboxWhere, sessionID, afterPos); err != nil {
				return err
			}
			if events, err = t.eventRows(sessionID, afterPos); err != nil {
				return err
			}
			if steps, err = t.stepRows(sessionID, afterPos); err != nil {
				return err
			}
		}
		t.fetched.Add(int64(len(msgs) + len(outbox) + len(events) + len(steps)))
		for _, m := range msgs {
			if m.Seq > afterPos {
				out = append(out, domain.LedgerEntry{Pos: m.Seq, Entry: "message", Kind: string(m.Kind), FromAgent: m.FromAgent, ToAgent: m.ToAgent, Seq: m.Seq,
					Payload: append(json.RawMessage(nil), m.Payload...), At: m.CreatedAt, Epoch: m.ProcessedEpoch, TraceContext: m.TraceContext, Speaker: m.Speaker,
					DeliverAt: domain.DueLater(m.DeliverAt, m.CreatedAt)})
			}
			if m.ProcessedPos > afterPos && m.ProcessedAt != nil {
				out = append(out, domain.LedgerEntry{Pos: m.ProcessedPos, Entry: domain.ProcessedEntry(*m), Kind: string(m.Kind), FromAgent: m.FromAgent, ToAgent: m.ToAgent, Seq: m.Seq,
					Payload: append(json.RawMessage(nil), m.Payload...), At: *m.ProcessedAt, Epoch: m.ProcessedEpoch, TraceContext: m.TraceContext})
			}
		}
		for _, e := range outbox {
			out = append(out, domain.LedgerEntry{Pos: e.Pos, Entry: "outbox", Kind: e.Kind, FromAgent: e.AgentID,
				Payload: append(json.RawMessage(nil), e.Payload...), At: e.CreatedAt, Epoch: e.Epoch, TraceContext: e.TraceContext, Speaker: e.Speaker, For: e.For, Uncarried: e.Uncarried})
		}
		out = append(out, events...)
		out = append(out, steps...)
		sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
		if limit > 0 && len(out) > limit {
			out = out[:limit]
		}
		return t.stampOrigin(sessionID, out)
	}()
	return out, err
}

// ledgerRowsLimited reads each source's first limit rows past afterPos.
func (t *tx) ledgerRowsLimited(sessionID string, afterPos int64, limit int) (msgs []*domain.Message, outbox []domain.OutboxEvent, events, steps []domain.LedgerEntry, err error) {
	if msgs, err = t.messages(ledgerMessagesLimitedWhere, sessionID, afterPos, limit, sessionID, afterPos, limit); err != nil {
		return
	}
	if events, err = t.eventRowsLimited(sessionID, afterPos, limit); err != nil {
		return
	}
	if outbox, err = t.outboxRows(ledgerOutboxLimitedWhere, sessionID, afterPos, limit); err != nil {
		return
	}
	steps, err = t.stepRowsLimited(sessionID, afterPos, limit)
	return
}

func (s *Store) LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	var out []domain.LedgerEntry
	err := s.run(ctx, "LedgerEvents", func(t *tx) error {
		events, err := t.eventRowsKinds(sessionID, kinds, afterPos, limit)
		if err != nil {
			return err
		}
		out = events
		return t.stampOrigin(sessionID, out)
	})
	return out, err
}

// sessionSteps is the snapshot's read of a session's steps, in t, by
// position: those committed after since (zero: any time), at most limit
// (0: every one).
func (t *tx) sessionSteps(sessionID string, since time.Time, limit int) ([]domain.TurnStep, error) {
	q, args := stepsQuery(sessionID, since, limit)
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.TurnStep
	for rows.Next() {
		st, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// stepsQuery is sessionSteps's statement and its arguments: the session's
// steps read by its actors' keys, the window named only when there is one.
func stepsQuery(sessionID string, since time.Time, limit int) (string, []any) {
	inner := `SELECT ` + stepCols + ` FROM turn_step_read WHERE session_id = ?`
	args := []any{sessionID}
	if !since.IsZero() {
		inner += ` AND committed_at > ?`
		args = append(args, ns(since))
	}
	if limit <= 0 {
		return inner + ` ORDER BY pos`, args
	}
	// the newest limit steps, read back in position order
	args = append(args, limit)
	return `SELECT * FROM (` + inner + ` ORDER BY pos DESC LIMIT ?) ORDER BY pos`, args
}

// SessionSnapshot implements domain.Ledger: every part in one read
// transaction, under the store's one lock. It runs the hook
// BetweenSnapshotReads sets between its parts (the lock held: a write the
// hook starts lands after the read). The sessions' rows, their actors, their
// events, their wakes and their bindings are one statement a kind over every
// id (an IN list of bound placeholders); the ledger, the steps, the outside
// rows and the head are each session's own read, since a position, a limit
// and a window are each session's.
func (s *Store) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	ids, err := q.Sessions()
	if err != nil {
		return nil, err
	}
	var out []domain.SessionSnapshot
	err = s.run(ctx, "SessionSnapshot", func(t *tx) error {
		out = nil
		in, args := inList(ids)
		rows, err := t.Query(`SELECT `+sessionReadCols+` FROM session WHERE id IN (`+in+`)`, args...)
		if err != nil {
			return err
		}
		byID := make(map[string]*domain.SessionSnapshot, len(ids))
		for rows.Next() {
			ses, err := scanSession(rows)
			if err != nil {
				rows.Close()
				return err
			}
			byID[ses.ID] = &domain.SessionSnapshot{Session: ses}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		var present []string
		for _, id := range ids {
			if _, ok := byID[id]; ok {
				present = append(present, id)
			}
		}
		if len(present) == 0 {
			return domain.NotFound("session", ids[0])
		}
		in, args = inList(present)
		agents, err := t.agents(`session_id IN (`+in+`)`, args...)
		if err != nil {
			return err
		}
		for _, a := range agents {
			snap := byID[a.SessionID]
			snap.Agents = append(snap.Agents, *a)
		}
		for _, id := range present {
			snap := byID[id]
			if snap.Head, err = t.head(id); err != nil {
				return err
			}
			if q.Ledger {
				if snap.Entries, err = t.ledgerSince(id, q.AfterPos, q.Limit); err != nil {
					return err
				}
			}
		}
		if s.betweenSnapshotReads != nil {
			s.betweenSnapshotReads()
		}
		for _, id := range present {
			snap := byID[id]
			switch {
			case q.Steps && q.Ledger:
				snap.Steps = q.StepsOfRows(snap.Entries)
			case q.Steps:
				if snap.Steps, err = t.sessionSteps(id, q.StepsCommittedSince, q.StepLimit); err != nil {
					return err
				}
			}
			if q.Outside {
				if snap.Outside, err = t.outsideSince(id, q.OutsideAfter, q.OutsideLimit); err != nil {
					return err
				}
			}
		}
		if len(q.EventKinds) > 0 {
			evs, err := t.eventsOf(present, q.EventKinds)
			if err != nil {
				return err
			}
			for _, ev := range evs {
				snap := byID[ev.session]
				snap.Events = append(snap.Events, ev.entry)
			}
		}
		if q.Wakes {
			msgs, err := t.messages(`session_id IN (`+in+`) AND kind = ? AND processed_at IS NULL`, append(append([]any(nil), args...), string(domain.KindWake))...)
			if err != nil {
				return err
			}
			for _, m := range msgs {
				snap := byID[m.SessionID]
				snap.Wakes = append(snap.Wakes, *m)
			}
		}
		if q.Bindings {
			bs, err := t.bindings(`session_id IN (`+in+`)`, args...)
			if err != nil {
				return err
			}
			for _, b := range bs {
				snap := byID[b.Session]
				snap.Bindings = append(snap.Bindings, *b)
			}
		}
		for _, id := range present {
			out = append(out, *byID[id])
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// inList is the placeholders of an IN list of ids and the ids as arguments.
func inList(ids []string) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(ids)), ","), args
}

// sessionEvent is a ledger event row with the session it belongs to.
type sessionEvent struct {
	session string
	entry   domain.LedgerEntry
}

// eventsOf is the events of kinds of every session in ids, in position order,
// each with the origin and fork point stamped (what stampOrigin does for one
// session's rows, joined on the one statement).
// eventsOfQuery is eventsOf's statement and its arguments: the sessions'
// events of the kinds, which seeks ledger_event_kind_idx (session, kind) once
// per pair and sorts the rows it returns (TestTheEventKindsReadSeeksItsIndex,
// docs/tasks.md K-81).
func eventsOfQuery(ids, kinds []string) (string, []any) {
	in, args := inList(ids)
	ks, kargs := inList(kinds)
	return `SELECT e.session_id, e.pos, e.agent_id, e.epoch, e.kind, e.payload, e.created_at, coalesce(lo.origin_pos, 0), we.pos IS NOT NULL
		  FROM ledger_event e
		  LEFT JOIN ledger_origin lo ON lo.pos = e.pos
		  LEFT JOIN write_end we ON we.session_id = e.session_id AND we.pos = e.pos
		 WHERE e.session_id IN (` + in + `) AND e.kind IN (` + ks + `) ORDER BY e.pos`, append(args, kargs...)
}

func (t *tx) eventsOf(ids, kinds []string) ([]sessionEvent, error) {
	q, args := eventsOfQuery(ids, kinds)
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sessionEvent
	for rows.Next() {
		var ev sessionEvent
		var payload sql.NullString
		var created int64
		e := &ev.entry
		if err := rows.Scan(&ev.session, &e.Pos, &e.FromAgent, &e.Epoch, &e.Kind, &payload, &created, &e.OriginPos, &e.ForkPoint); err != nil {
			return nil, err
		}
		e.Entry = domain.EntryEvent
		e.Payload = rawOf(payload)
		e.At = fromNS(created)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// head is a session's ledger head: the highest position a row of it holds.
func (t *tx) head(sessionID string) (int64, error) {
	var head int64
	err := t.QueryRow(headQuery, sessionID).Scan(&head)
	return head, err
}

// headQuery is head's statement: the highest position of the session's
// rows, each source's by a seek of an index in position order (a max over
// an index is its last entry), never a read of the session's rows
// (docs/tasks.md K-81; the plans are read by TestTheHeadReadSeeksEachSource):
// the messages' seq and processed position, the outbox rows, the events, the
// steps (each by its session's index, docs/bugs.md K-82), and the actors'
// close positions.
const headQuery = `SELECT max(
	(SELECT coalesce(max(seq), 0) FROM message INDEXED BY message_session_idx WHERE session_id = ?1),
	(SELECT coalesce(max(processed_pos), 0) FROM message INDEXED BY message_session_pos_idx WHERE session_id = ?1 AND processed_pos > 0),
	(SELECT coalesce(max(pos), 0) FROM outbox_event INDEXED BY outbox_session_pos_idx WHERE session_id = ?1),
	(SELECT coalesce(max(pos), 0) FROM ledger_event INDEXED BY ledger_event_session_idx WHERE session_id = ?1),
	(SELECT coalesce(max(pos), 0) FROM turn_step INDEXED BY turn_step_session_pos_idx WHERE session_id = ?1),
	(SELECT coalesce(max(closed_pos), 0) FROM agent WHERE session_id = ?1))`

// StoreNow implements domain.StoreClock: the database's own clock
// (julianday('now'), to the millisecond), read inside a call to the database
// so that a closed one answers unavailable as every call does. A SQLite store
// is one node's file, so this is the node's wall clock; the clock Open may be
// given (WithClock) is for measuring calls alone and is not read here
// (TestTheStoresClockIsReadOnlyByItsMeasurements).
func (s *Store) StoreNow(ctx context.Context) (time.Time, error) {
	var at time.Time
	err := s.run(ctx, "StoreNow", func(t *tx) error {
		var ms int64
		if err := t.QueryRow(`SELECT CAST(ROUND((julianday('now') - 2440587.5) * 86400000) AS INTEGER)`).Scan(&ms); err != nil {
			return err
		}
		at = time.UnixMilli(ms).UTC()
		return nil
	})
	return at, err
}

var _ domain.StoreClock = (*Store)(nil)
