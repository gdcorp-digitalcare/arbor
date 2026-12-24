package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The row codecs: each domain struct in and out of its table.

// ---- sessions -------------------------------------------------------------

const sessionCols = "id, external_id, entry_agent, app, release_version, status, grants, labels, params, meter, caps, created_at, closed_at, forked_from, participants, revision, partition, partition_mode, build, manifest, archive, successor, predecessor, kind"

// sessionReadCols is what a read selects: the written columns, the
// placement the table derives from the id, and the clock's offset
// (Sessions.AdvanceClock's), the outcome the close wrote and the origin an
// import recorded.
const sessionReadCols = sessionCols + ", placement, clock_offset_ms, outcome, origin_app, origin_partition"

type scanner interface{ Scan(dest ...any) error }

func scanSession(r scanner) (domain.Session, error) {
	var s domain.Session
	var status, grants, labels, participants, meter, caps string
	var params, forked, manifest, archive, outcome sql.NullString
	var created, offsetMS int64
	var closed sql.NullInt64
	if err := r.Scan(&s.ID, &s.ExternalID, &s.EntryAgent, &s.App, &s.Release, &status, &grants, &labels, &params, &meter, &caps, &created, &closed, &forked, &participants, &s.Revision, &s.Partition, &s.PartitionMode, &s.Build, &manifest, &archive, &s.Successor, &s.Predecessor, &s.Kind, &s.Placement, &offsetMS, &outcome, &s.OriginApp, &s.OriginPartition); err != nil {
		return domain.Session{}, err
	}
	if outcome.Valid && outcome.String != "" {
		var o domain.Outcome
		if err := json.Unmarshal([]byte(outcome.String), &o); err != nil {
			return domain.Session{}, fmt.Errorf("decode outcome: %w", err)
		}
		s.Outcome = &o
	}
	s.ClockOffset = time.Duration(offsetMS) * time.Millisecond
	if archive.Valid && archive.String != "" {
		var a domain.SessionArchive
		if err := json.Unmarshal([]byte(archive.String), &a); err != nil {
			return domain.Session{}, fmt.Errorf("decode archive: %w", err)
		}
		a.At = a.At.UTC()
		s.Archive = &a
	}
	var err error
	if s.Meter, s.Caps, err = decodeMeterCaps(meter, caps); err != nil {
		return domain.Session{}, err
	}
	if forked.Valid && forked.String != "" {
		var o domain.ForkOrigin
		if err := json.Unmarshal([]byte(forked.String), &o); err != nil {
			return domain.Session{}, fmt.Errorf("decode forked_from: %w", err)
		}
		s.ForkedFrom = &o
	}
	s.Status = domain.SessionStatus(status)
	if err := json.Unmarshal([]byte(grants), &s.Grants); err != nil {
		return domain.Session{}, fmt.Errorf("decode grants: %w", err)
	}
	if err := json.Unmarshal([]byte(labels), &s.Labels); err != nil {
		return domain.Session{}, fmt.Errorf("decode labels: %w", err)
	}
	if participants != "" && participants != "[]" {
		if err := json.Unmarshal([]byte(participants), &s.Participants); err != nil {
			return domain.Session{}, fmt.Errorf("decode participants: %w", err)
		}
	}
	s.Params = rawOf(params)
	s.Manifest = rawOf(manifest)
	s.CreatedAt = fromNS(created)
	s.ClosedAt = fromNSP(closed)
	return s, nil
}

func (t *tx) insertSession(s domain.Session) error {
	grants := s.Grants
	if grants == nil {
		grants = []domain.Grant{}
	}
	labels := s.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	var forked any
	if s.ForkedFrom != nil {
		forked = mustJSON(s.ForkedFrom)
	}
	var outcome any
	if s.Outcome != nil {
		outcome = mustJSON(s.Outcome)
	}
	_, err := t.Exec(`INSERT INTO session (`+sessionCols+`, outcome, origin_app, origin_partition) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', ?, ?, ?, ?, ?)`,
		s.ID, s.ExternalID, s.EntryAgent, s.App, s.Release, string(s.Status), mustJSON(grants), mustJSON(labels), jsonText(s.Params), meterText(s.Meter), capsText(s.Caps), ns(s.CreatedAt), nsp(s.ClosedAt), forked, participantsJSON(s.Participants), s.Revision, s.Partition, string(s.PartitionMode), s.Build, jsonText(s.Manifest), s.Predecessor, string(s.Kind.OrLive()), outcome, s.OriginApp, s.OriginPartition)
	if err != nil {
		return err
	}
	return t.indexSubjects(s.ID, s.Participants)
}

// indexSubjects keeps session_subject (SessionFilter.Participant) to the
// session's present participants.
func (t *tx) indexSubjects(sessionID string, ps []domain.Participant) error {
	if _, err := t.Exec(`DELETE FROM session_subject WHERE session_id = ?`, sessionID); err != nil {
		return err
	}
	for _, p := range ps {
		if !p.Present() || p.Subject == "" {
			continue
		}
		if _, err := t.Exec(`INSERT OR IGNORE INTO session_subject (subject, session_id) VALUES (?, ?)`, p.Subject, sessionID); err != nil {
			return err
		}
	}
	return nil
}

func participantsJSON(ps []domain.Participant) string {
	if ps == nil {
		ps = []domain.Participant{}
	}
	return mustJSON(ps)
}

// setParticipants replaces a session's participant list.
func (t *tx) setParticipants(sessionID string, ps []domain.Participant) error {
	if _, err := t.Exec(`UPDATE session SET participants = ? WHERE id = ?`, participantsJSON(ps), sessionID); err != nil {
		return err
	}
	return t.indexSubjects(sessionID, ps)
}

// insertParticipantEvent writes a participant ledger event.
func (t *tx) insertParticipantEvent(sessionID, kind string, p domain.Participant, now time.Time) error {
	ev := domain.ParticipantLedgerEvent(kind, p)
	return t.insertEvent(sessionID, "", 0, ev.Kind, ev.Payload, now)
}

func (t *tx) getSession(id string) (domain.Session, bool, error) {
	s, err := scanSession(t.QueryRow(`SELECT `+sessionReadCols+` FROM session WHERE id = ?`, id))
	if isNoRows(err) {
		return domain.Session{}, false, nil
	}
	return s, err == nil, err
}

// ---- agents ---------------------------------------------------------------

const agentCols = "id, session_id, parent_id, path, definition_urn, modules, status, state, epoch, lease_holder, lease_expires_at, " +
	"last_turn_at, turn_count, failed_turns, meter, idle_nanos, max_lifetime_at, created_at, closed_at, granted, caps, subtree, " +
	"name, state_release, instance_key, ledger_head, projection, closed_pos, final_epoch, principal_kind, principal_participant, " +
	"spawned_session_step, last_session_step, initial_projection"

func scanAgent(r scanner) (domain.Agent, error) {
	var a domain.Agent
	var status, modules string
	var state, projection, initialProjection sql.NullString
	var leaseExp, lastTurn, closed sql.NullInt64
	var idle, maxLife, created int64
	var granted, meter, caps, subtree, principalKind string
	if err := r.Scan(&a.ID, &a.SessionID, &a.ParentID, &a.Path, &a.DefinitionURN, &modules, &status, &state, &a.Epoch, &a.LeaseHolder, &leaseExp,
		&lastTurn, &a.TurnCount, &a.FailedTurns, &meter, &idle, &maxLife, &created, &closed, &granted, &caps, &subtree,
		&a.Name, &a.StateRelease, &a.InstanceKey, &a.LedgerHead, &projection, &a.ClosedPos, &a.FinalEpoch, &principalKind, &a.Principal.Participant,
		&a.SpawnedSessionStep, &a.LastSessionStep, &initialProjection); err != nil {
		return domain.Agent{}, err
	}
	var err error
	if a.Meter, a.Caps, err = decodeMeterCaps(meter, caps); err != nil {
		return domain.Agent{}, err
	}
	if a.Subtree, _, err = decodeMeterCaps(subtree, ""); err != nil {
		return domain.Agent{}, err
	}
	a.Status = domain.AgentStatus(status)
	a.Principal.Kind = domain.ActorPrincipalKind(principalKind)
	if err := json.Unmarshal([]byte(modules), &a.Modules); err != nil {
		return domain.Agent{}, fmt.Errorf("decode modules: %w", err)
	}
	if err := json.Unmarshal([]byte(granted), &a.Granted); err != nil {
		return domain.Agent{}, fmt.Errorf("decode granted: %w", err)
	}
	if len(a.Granted) == 0 {
		a.Granted = nil
	}
	a.State = rawOf(state)
	a.Projection = rawOf(projection)
	a.InitialProjection = rawOf(initialProjection)
	a.LeaseExpiresAt = fromNSP(leaseExp)
	a.LastTurnAt = fromNSP(lastTurn)
	a.Idle = domain.Duration(idle)
	a.MaxLifetimeAt = fromNS(maxLife)
	a.CreatedAt = fromNS(created)
	a.ClosedAt = fromNSP(closed)
	return a, nil
}

func (t *tx) insertAgent(a domain.Agent) error {
	modules := a.Modules
	if modules == nil {
		modules = map[string]json.RawMessage{}
	}
	if a.Status == "" {
		a.Status = domain.AgentInitializing
	}
	_, err := t.Exec(`INSERT INTO agent (`+agentCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.SessionID, a.ParentID, a.Path, a.DefinitionURN, mustJSON(modules), string(a.Status), jsonText(a.State), a.Epoch, a.LeaseHolder, nsp(a.LeaseExpiresAt),
		nsp(a.LastTurnAt), a.TurnCount, a.FailedTurns, meterText(a.Meter), int64(a.Idle), ns(a.MaxLifetimeAt), ns(a.CreatedAt), nsp(a.ClosedAt), mustJSON(orNoAddresses(a.Granted)), capsText(a.Caps), meterText(a.Subtree),
		a.Name, a.StateRelease, a.InstanceKey, a.LedgerHead, jsonText(a.Projection), a.ClosedPos, a.FinalEpoch, string(a.Principal.Kind), a.Principal.Participant,
		a.SpawnedSessionStep, a.LastSessionStep, jsonText(a.InitialProjection))
	return err
}

// saveAgent writes every mutable column of a back.
func (t *tx) saveAgent(a *domain.Agent) error {
	_, err := t.Exec(`UPDATE agent SET status = ?, state = ?, epoch = ?, lease_holder = ?, lease_expires_at = ?, last_turn_at = ?,
		turn_count = ?, failed_turns = ?, meter = ?, subtree = ?, closed_at = ?, closed_pos = ?,
		state_release = ?, ledger_head = ?, projection = ?, final_epoch = ?, last_session_step = ? WHERE id = ?`,
		string(a.Status), jsonText(a.State), a.Epoch, a.LeaseHolder, nsp(a.LeaseExpiresAt), nsp(a.LastTurnAt),
		a.TurnCount, a.FailedTurns, meterText(a.Meter), meterText(a.Subtree), nsp(a.ClosedAt), a.ClosedPos,
		a.StateRelease, a.LedgerHead, jsonText(a.Projection), a.FinalEpoch, a.LastSessionStep, a.ID)
	return err
}

func (t *tx) getAgent(id string) (*domain.Agent, error) {
	a, err := scanAgent(t.QueryRow(`SELECT `+agentCols+` FROM agent WHERE id = ?`, id))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (t *tx) agentExists(id string) (bool, error) {
	var n int
	err := t.QueryRow(`SELECT count(*) FROM agent WHERE id = ?`, id).Scan(&n)
	return n > 0, err
}

// agents lists the rows matching where, in creation order.
func (t *tx) agents(where string, args ...any) ([]*domain.Agent, error) {
	q := `SELECT ` + agentCols + ` FROM agent`
	if where != "" {
		q += ` WHERE ` + where
	}
	rows, err := t.Query(q+` ORDER BY created_at, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}

// subtree is root and its descendants, parents before children, in
// creation order within a generation.
func (t *tx) subtree(root *domain.Agent) ([]*domain.Agent, error) {
	// the children of each actor by its parent (agent_parent_idx), so the
	// walk reads the subtree and no other actor of the session
	out := []*domain.Agent{root}
	for i := 0; i < len(out); i++ {
		kids, err := t.agents(`parent_id = ?`, out[i].ID)
		if err != nil {
			return nil, err
		}
		out = append(out, kids...)
	}
	// parents before children, level by level, oldest first within a
	// level: every store walks a subtree in this order
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := domain.DepthOf(out[i].Path), domain.DepthOf(out[j].Path)
		if di != dj {
			return di < dj
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ---- messages -------------------------------------------------------------

const messageCols = "seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, trace_context, created_at, processed_at, processed_epoch, processed_pos, via, speaker, withdrawn"

func scanMessage(r scanner) (domain.Message, error) {
	var m domain.Message
	var kind string
	var payload sql.NullString
	var deliver, created int64
	var processed sql.NullInt64
	var via, speaker sql.NullString
	var withdrawn int
	if err := r.Scan(&m.Seq, &m.ID, &m.SessionID, &m.ToAgent, &m.FromAgent, &kind, &payload, &deliver, &m.TraceContext, &created, &processed, &m.ProcessedEpoch, &m.ProcessedPos, &via, &speaker, &withdrawn); err != nil {
		return domain.Message{}, err
	}
	var err error
	if m.Speaker, err = speakerOf(speaker); err != nil {
		return domain.Message{}, err
	}
	if via.Valid && via.String != "" {
		var d domain.Delivery
		if err := json.Unmarshal([]byte(via.String), &d); err != nil {
			return domain.Message{}, fmt.Errorf("decode via: %w", err)
		}
		m.Via = &d
	}
	m.Kind = domain.MessageKind(kind)
	m.Payload = rawOf(payload)
	m.DeliverAt = fromNS(deliver)
	m.CreatedAt = fromNS(created)
	m.ProcessedAt = fromNSP(processed)
	m.Withdrawn = withdrawn != 0
	return m, nil
}

// insertMessage assigns the next ledger position as seq and stores a copy.
func (t *tx) insertMessage(m domain.Message, now time.Time) (int64, error) {
	if m.DeliverAt.IsZero() {
		m.DeliverAt = now
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	seq, err := t.nextPos(m.SessionID)
	if err != nil {
		return 0, err
	}
	_, err = t.Exec(`INSERT INTO message (`+messageCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, 0, 0, ?, ?, 0)`,
		seq, m.ID, m.SessionID, m.ToAgent, m.FromAgent, string(m.Kind), jsonText(m.Payload), ns(m.DeliverAt), m.TraceContext, ns(m.CreatedAt), viaText(m.Via), speakerText(m.Speaker))
	return seq, err
}

// speakerText is a message's or an outbox row's speaker as stored: JSON,
// or NULL.
func speakerText(sp *domain.Speaker) any {
	if sp == nil {
		return nil
	}
	return mustJSON(sp)
}

// speakerOf is a stored speaker: nil for NULL.
func speakerOf(v sql.NullString) (*domain.Speaker, error) {
	if !v.Valid || v.String == "" {
		return nil, nil
	}
	var sp domain.Speaker
	if err := json.Unmarshal([]byte(v.String), &sp); err != nil {
		return nil, fmt.Errorf("decode speaker: %w", err)
	}
	return &sp, nil
}

// viaText is a message's Via as stored: JSON, or NULL.
func viaText(d *domain.Delivery) any {
	if d == nil {
		return nil
	}
	return mustJSON(d)
}

// messagesQuery is the read of the messages where names, in seq order.
func messagesQuery(where string) string {
	q := `SELECT ` + messageCols + ` FROM message`
	if where != "" {
		q += ` WHERE ` + where
	}
	return q + ` ORDER BY seq`
}

func (t *tx) messages(where string, args ...any) ([]*domain.Message, error) {
	return t.messagesPage(0, where, args...)
}

// messagesPage is messages cut to its first limit rows by seq (0: all).
func (t *tx) messagesPage(limit int, where string, args ...any) ([]*domain.Message, error) {
	q := messagesQuery(where)
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// due is the agent's unprocessed messages deliverable at now, in seq order.
func (t *tx) due(agentID string, now time.Time) ([]domain.Message, error) {
	ms, err := t.messages(`to_agent = ? AND processed_at IS NULL AND deliver_at <= ?`, agentID, ns(now))
	if err != nil {
		return nil, err
	}
	out := make([]domain.Message, 0, len(ms))
	for _, m := range ms {
		out = append(out, *m)
	}
	return out, nil
}

// ---- steps ----------------------------------------------------------------

// stepCols is a step as turn_step_read reads it (the entries joined, the
// fork's rekey last); stepInsert writes one, its entries a ref, its session
// its agent's (the agent's row written first).
const (
	stepCols   = "agent_id, epoch, step, pos, session_step, entries, processed, meter, final, committed_at, notes, projection, rekey"
	stepInsert = `INSERT INTO turn_step (agent_id, session_id, epoch, step, pos, session_step, entries_ref, processed, meter, final, committed_at, notes, projection)
		VALUES (?1, (SELECT session_id FROM agent WHERE id = ?1), ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)`
)

func scanStep(r scanner) (domain.TurnStep, error) {
	var st domain.TurnStep
	var entries, meter, notes, projection, rekey sql.NullString
	var processed string
	var final int
	var committed int64
	if err := r.Scan(&st.AgentID, &st.Epoch, &st.Step, &st.Pos, &st.SessionStep, &entries, &processed, &meter, &final, &committed, &notes, &projection, &rekey); err != nil {
		return domain.TurnStep{}, err
	}
	var err error
	if st.Entries, err = rekeyed(rawOf(entries), rekey); err != nil {
		return domain.TurnStep{}, err
	}
	if err := json.Unmarshal([]byte(processed), &st.Processed); err != nil {
		return domain.TurnStep{}, fmt.Errorf("decode processed: %w", err)
	}
	if len(st.Processed) == 0 {
		st.Processed = nil
	}
	if st.Meter, _, err = decodeMeterCaps(meter.String, ""); err != nil {
		return domain.TurnStep{}, err
	}
	if st.Notes, err = decodeNotes(notes); err != nil {
		return domain.TurnStep{}, err
	}
	st.Projection = rawOf(projection)
	st.Final = final != 0
	st.CommittedAt = fromNS(committed)
	return st, nil
}

// notesText is a step's notes as stored: a JSON list, '[]' for none.
func notesText(ns []domain.Note) string {
	if len(ns) == 0 {
		return "[]"
	}
	return mustJSON(ns)
}

// decodeNotes reads a notes column; none reads back as nil.
func decodeNotes(s sql.NullString) ([]domain.Note, error) {
	if !s.Valid || s.String == "" || s.String == "[]" {
		return nil, nil
	}
	var ns []domain.Note
	if err := json.Unmarshal([]byte(s.String), &ns); err != nil {
		return nil, fmt.Errorf("decode notes: %w", err)
	}
	if len(ns) == 0 {
		return nil, nil
	}
	return ns, nil
}

func (t *tx) steps(agentID string, epoch int64) ([]domain.TurnStep, error) {
	return t.querySteps(`SELECT `+stepCols+` FROM turn_step_read WHERE agent_id = ? AND epoch = ? ORDER BY step`, agentID, epoch)
}

// openTurn is the agent's unfinished turn: every step committed since its
// newest final step, across however many epochs the turn took, oldest
// first; none when its newest step is final (or it has none).
func (t *tx) openTurn(agentID string) ([]domain.TurnStep, error) {
	var epoch, step int64
	err := t.QueryRow(`SELECT epoch, step FROM turn_step WHERE agent_id = ? AND final <> 0 ORDER BY epoch DESC, step DESC LIMIT 1`, agentID).Scan(&epoch, &step)
	if err != nil && !isNoRows(err) {
		return nil, err
	}
	return t.querySteps(`SELECT `+stepCols+` FROM turn_step_read WHERE agent_id = ? AND (epoch > ? OR (epoch = ? AND step > ?)) ORDER BY epoch, step`,
		agentID, epoch, epoch, step)
}

func (t *tx) querySteps(query string, args ...any) ([]domain.TurnStep, error) {
	rows, err := t.Query(query, args...)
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

// ---- outbox ---------------------------------------------------------------

// outboxCols is an outbox row as outbox_read reads it (the payload joined,
// the fork's rekey last); outboxInsert writes one, its payload a ref, its
// session its agent's (the agent's row written first).
const (
	outboxCols   = "agent_id, epoch, pos, kind, payload, trace_context, created_at, pumped_at, for_whom, speaker, uncarried, rekey"
	outboxInsert = `INSERT INTO outbox_event (agent_id, session_id, epoch, pos, kind, payload_ref, trace_context, created_at, pumped_at, for_whom, speaker, uncarried)
		VALUES (?1, (SELECT session_id FROM agent WHERE id = ?1), ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)`
)

func scanOutbox(r scanner) (domain.OutboxEvent, error) {
	var e domain.OutboxEvent
	var payload, speaker, rekey sql.NullString
	var created int64
	var pumped sql.NullInt64
	var forWhom string
	var uncarried int
	if err := r.Scan(&e.AgentID, &e.Epoch, &e.Pos, &e.Kind, &payload, &e.TraceContext, &created, &pumped, &forWhom, &speaker, &uncarried, &rekey); err != nil {
		return domain.OutboxEvent{}, err
	}
	var err error
	if e.Speaker, err = speakerOf(speaker); err != nil {
		return domain.OutboxEvent{}, err
	}
	if e.Payload, err = rekeyed(rawOf(payload), rekey); err != nil {
		return domain.OutboxEvent{}, err
	}
	e.CreatedAt = fromNS(created)
	e.PumpedAt = fromNSP(pumped)
	e.For = domain.EntryFor(forWhom)
	e.Uncarried = uncarried != 0
	return e, nil
}

// insertOutbox writes outbox row e, its payload stored once (putBlob).
func (t *tx) insertOutbox(e domain.OutboxEvent) error {
	ref, err := t.putBlob(e.Payload)
	if err != nil {
		return err
	}
	return t.insertOutboxRef(e, ref)
}

// insertOutboxRef writes outbox row e naming the blob ref (NULL for none).
func (t *tx) insertOutboxRef(e domain.OutboxEvent, ref any) error {
	_, err := t.Exec(outboxInsert, e.AgentID, e.Epoch, e.Pos, e.Kind, ref, e.TraceContext, ns(e.CreatedAt), nsp(e.PumpedAt), string(e.For), speakerText(e.Speaker), boolInt(e.Uncarried))
	return err
}

// outboxQuery is the read of the outbox rows where names, in position order.
func outboxQuery(where string) string {
	q := `SELECT ` + outboxCols + ` FROM outbox_read`
	if where != "" {
		q += ` WHERE ` + where
	}
	return q + ` ORDER BY pos`
}

func (t *tx) outboxRows(where string, args ...any) ([]domain.OutboxEvent, error) {
	rows, err := t.Query(outboxQuery(where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.OutboxEvent
	for rows.Next() {
		e, err := scanOutbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- helpers shared with the memory store's logic -------------------------

func sortAgents(out []*domain.Agent) {
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
}

// ---- ledger events --------------------------------------------------------

// insertEvent writes one typed platform decision at the next ledger position.
func (t *tx) insertEvent(sessionID, agentID string, epoch int64, kind string, payload json.RawMessage, now time.Time) error {
	_, err := t.insertEventAt(sessionID, agentID, epoch, kind, payload, now)
	return err
}

// insertEventAt is insertEvent reporting the position.
func (t *tx) insertEventAt(sessionID, agentID string, epoch int64, kind string, payload json.RawMessage, now time.Time) (int64, error) {
	pos, err := t.nextPos(sessionID)
	if err != nil {
		return 0, err
	}
	_, err = t.Exec(`INSERT INTO ledger_event (pos, session_id, agent_id, epoch, kind, payload, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		pos, sessionID, agentID, epoch, kind, jsonText(payload), ns(now))
	return pos, err
}

// eventRowsQuery is eventRows's statement, pinned to the session's index so
// it cannot plan the database-wide range of positions (docs/bugs.md K-79).
const eventRowsQuery = eventRowsSelect + ` INDEXED BY ledger_event_session_idx WHERE session_id = ? AND pos > ? ORDER BY pos`

const eventRowsSelect = `SELECT pos, agent_id, epoch, kind, payload, created_at FROM ledger_event`

// eventRows reads a session's ledger events past a position.
func (t *tx) eventRows(sessionID string, afterPos int64) ([]domain.LedgerEntry, error) {
	return t.eventEntries(eventRowsQuery, sessionID, afterPos)
}

// eventRowsLimited is the first limit of them (docs/tasks.md K-81).
func (t *tx) eventRowsLimited(sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	return t.eventEntries(ledgerEventsLimitedQuery, sessionID, afterPos, limit)
}

func (t *tx) eventEntries(q string, args ...any) ([]domain.LedgerEntry, error) {
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.LedgerEntry
	for rows.Next() {
		var e domain.LedgerEntry
		var payload sql.NullString
		var created int64
		if err := rows.Scan(&e.Pos, &e.FromAgent, &e.Epoch, &e.Kind, &payload, &created); err != nil {
			return nil, err
		}
		e.Entry = domain.EntryEvent
		e.Payload = rawOf(payload)
		e.At = fromNS(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

// eventRowsKinds is eventRows narrowed to kinds (nil/empty: every kind) and
// limited, for LedgerEvents: a reader that only wants specific event kinds
// is not made to read every event of the session, let alone every row.
func (t *tx) eventRowsKinds(sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	q := `SELECT pos, agent_id, epoch, kind, payload, created_at FROM ledger_event WHERE session_id = ? AND pos > ?`
	args := []any{sessionID, afterPos}
	if len(kinds) > 0 {
		q += ` AND kind IN (` + strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",") + `)`
		for _, k := range kinds {
			args = append(args, k)
		}
	}
	q += ` ORDER BY pos`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.LedgerEntry
	for rows.Next() {
		var e domain.LedgerEntry
		var payload sql.NullString
		var created int64
		if err := rows.Scan(&e.Pos, &e.FromAgent, &e.Epoch, &e.Kind, &payload, &created); err != nil {
			return nil, err
		}
		e.Entry = domain.EntryEvent
		e.Payload = rawOf(payload)
		e.At = fromNS(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

// stepRowsQuery is stepRows' statement: a session's steps past a position.
const stepRowsQuery = `SELECT ` + stepCols + ` FROM turn_step_read WHERE session_id = ? AND pos > ? ORDER BY pos`

// stepRows reads a session's committed steps past a ledger position, each as
// a "step" ledger entry carrying the step itself: the ledger read's steps,
// and so a ledger page's (domain.SnapshotQuery.StepsOfRows).
func (t *tx) stepRows(sessionID string, afterPos int64) ([]domain.LedgerEntry, error) {
	return t.stepEntries(stepRowsQuery, sessionID, afterPos)
}

// stepRowsLimited is a session's first limit steps past a position
// (docs/bugs.md K-81, K-82).
func (t *tx) stepRowsLimited(sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	return t.stepEntries(ledgerStepsLimitedQuery, sessionID, afterPos, limit)
}

func (t *tx) stepEntries(q string, args ...any) ([]domain.LedgerEntry, error) {
	rows, err := t.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.LedgerEntry
	for rows.Next() {
		st, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		stp := st
		out = append(out, domain.LedgerEntry{Pos: st.Pos, Entry: domain.EntryStep, FromAgent: st.AgentID, At: st.CommittedAt, Epoch: st.Epoch, Step: &stp})
	}
	return out, rows.Err()
}

// spawnEventPayload is what a spawn ledger event says about the child.
func spawnEventPayload(child domain.Agent) json.RawMessage {
	caps := child.Caps
	if caps == nil {
		caps = []domain.Cap{}
	}
	raw, _ := json.Marshal(map[string]any{"child": child.ID, "definition": child.DefinitionURN, "caps": caps, "granted": orNoAddresses(child.Granted)})
	return raw
}

// meterText is a meter's column: {} for none.
func meterText(m domain.Meter) string {
	if m = m.Clone(); m == nil {
		return "{}"
	}
	return mustJSON(m)
}

// capsText is a caps column: [] for none.
func capsText(caps []domain.Cap) string {
	if caps == nil {
		return "[]"
	}
	return mustJSON(caps)
}

// decodeMeterCaps reads a meter column and a caps column ("" for none).
func decodeMeterCaps(meter, caps string) (domain.Meter, []domain.Cap, error) {
	var m domain.Meter
	if meter != "" && meter != "{}" {
		if err := json.Unmarshal([]byte(meter), &m); err != nil {
			return nil, nil, fmt.Errorf("decode meter: %w", err)
		}
	}
	var c []domain.Cap
	if caps != "" && caps != "[]" {
		if err := json.Unmarshal([]byte(caps), &c); err != nil {
			return nil, nil, fmt.Errorf("decode caps: %w", err)
		}
	}
	return m.Clone(), c, nil
}

// orNoAddresses is the addresses, [] for none.
func orNoAddresses(as []domain.Address) []domain.Address {
	if as == nil {
		return []domain.Address{}
	}
	return as
}
