package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Bindings (docs/2026-10-04-design-kernel.md §5): the binder runs in Go inside the
// write's transaction. The store is single-writer (s.mu), so the entries a
// write added are exactly those past the position it started at.

const bindingCols = "id, session_id, source_kind, source_actor, source_definition, descendants, source_roles, types, target_actor, target_stream, made, position, created_pos"

func scanBinding(r scanner) (domain.Binding, error) {
	var b domain.Binding
	var kind, made, roles, types string
	var descendants int
	if err := r.Scan(&b.ID, &b.Session, &kind, &b.Source.Actor, &b.Source.Definition, &descendants, &roles, &types,
		&b.Target.Actor, &b.Target.Stream, &made, &b.Position, &b.Created); err != nil {
		return domain.Binding{}, err
	}
	if err := json.Unmarshal([]byte(roles), &b.Source.Roles); err != nil {
		return domain.Binding{}, fmt.Errorf("decode source roles: %w", err)
	}
	if len(b.Source.Roles) == 0 {
		b.Source.Roles = nil
	}
	b.Source.Kind = domain.BindingSourceKind(kind)
	b.Source.Descendants = descendants != 0
	b.Made = domain.BindingMaker(made)
	if err := json.Unmarshal([]byte(types), &b.Types); err != nil {
		return domain.Binding{}, fmt.Errorf("decode types: %w", err)
	}
	if len(b.Types) == 0 {
		b.Types = nil
	}
	return b, nil
}

func (t *tx) bindings(where string, args ...any) ([]*domain.Binding, error) {
	q := `SELECT ` + bindingCols + ` FROM binding`
	if where != "" {
		q += ` WHERE ` + where
	}
	rows, err := t.Query(q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Binding
	for rows.Next() {
		b, err := scanBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &b)
	}
	return out, rows.Err()
}

func strs(v []string) string {
	if v == nil {
		v = []string{}
	}
	return mustJSON(v)
}

// insertBinding writes a binding as given (Position as is).
func (t *tx) insertBinding(b domain.Binding) error {
	_, err := t.Exec(`INSERT INTO binding (`+bindingCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Session, string(b.Source.Kind), b.Source.Actor, b.Source.Definition, boolInt(b.Source.Descendants),
		strs(b.Source.Roles), strs(b.Types), b.Target.Actor, b.Target.Stream, string(b.Made), b.Position, b.Created)
	return err
}

// addBinding stores a binding: StartNow begins at the current position;
// a binding with history (Position 0, an actor target) gets it delivered
// at once.
func (t *tx) addBinding(b domain.Binding, node string) error {
	c := domain.CloneBinding(b)
	pos, err := t.pos()
	if err != nil {
		return err
	}
	if c.StartNow {
		c.Position = pos
	}
	c.Created, c.StartNow = pos, false
	if err := t.insertBinding(c); err != nil {
		return err
	}
	if c.Position == 0 && !c.IsStream() {
		return t.deliverTo(0, node, &c)
	}
	return nil
}

// checkBindings refuses bindings no store could keep: a malformed one
// (req.invalid), a taken or repeated id (conflict.duplicate), an actor
// source or target that is no agent of the session and not one known says
// is coming (not_found.agent).
func (t *tx) checkBindings(sessionID string, bindings []domain.Binding, known func(id string) bool) error {
	seen := map[string]bool{}
	for _, b := range bindings {
		if err := b.Validate(); err != nil {
			return err
		}
		var n int
		if err := t.QueryRow(`SELECT count(*) FROM binding WHERE id = ?`, b.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 || seen[b.ID] {
			return domain.New(domain.CodeDuplicate, fmt.Sprintf("binding %q already exists", b.ID))
		}
		seen[b.ID] = true
	}
	for _, b := range bindings {
		refs := []string{b.Target.Actor + b.Target.Stream}
		if b.Source.Kind == domain.BindActor || b.Source.Kind == domain.BindForest {
			refs = append(refs, b.Source.Actor)
		}
		for _, id := range refs {
			if known(id) {
				continue
			}
			a, err := t.getAgent(id)
			if err != nil {
				return err
			}
			if a == nil || a.SessionID != sessionID {
				return domain.NotFound("agent", id)
			}
		}
	}
	return nil
}

// boundEntry is a matchable entry with its session.
type boundEntry struct {
	domain.BoundEntry
	session string
}

// entriesAfter is every entry past position after, in position order:
// outbox rows and event rows (For none).
func (t *tx) entriesAfter(after int64) ([]boundEntry, error) {
	var out []boundEntry
	rows, err := t.Query(`SELECT e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.speaker, e.rekey
		FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE e.pos > ?`, after)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e boundEntry
		var payload, speaker, rekey sql.NullString
		var forWhom string
		var at int64
		if err := rows.Scan(&e.Pos, &e.Source, &e.session, &e.Type, &payload, &forWhom, &e.Trace, &at, &speaker, &rekey); err != nil {
			rows.Close()
			return nil, err
		}
		if e.Speaker, err = speakerOf(speaker); err != nil {
			rows.Close()
			return nil, err
		}
		body, err := rekeyed(rawOf(payload), rekey)
		if err != nil {
			rows.Close()
			return nil, err
		}
		e.Entry, e.Body, e.For, e.At = domain.BoundOutbox, body, domain.EntryFor(forWhom), fromNS(at)
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = t.Query(`SELECT pos, agent_id, session_id, kind, payload, created_at FROM ledger_event WHERE pos > ?`, after)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e boundEntry
		var payload sql.NullString
		var at int64
		if err := rows.Scan(&e.Pos, &e.Source, &e.session, &e.Type, &payload, &at); err != nil {
			rows.Close()
			return nil, err
		}
		e.Entry, e.Body, e.For, e.At = domain.BoundEvent, rawOf(payload), domain.ForNone, fromNS(at)
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out, nil
}

// rootOf is the root of a's tree (a itself when it is one).
func (t *tx) rootOf(a *domain.Agent, cache map[string]*domain.Agent) (*domain.Agent, error) {
	if a == nil {
		return nil, nil
	}
	id := strings.Split(strings.Trim(a.Path, "/"), "/")[0]
	if id == "" || id == a.ID {
		return a, nil
	}
	r, err := t.cachedAgent(id, cache)
	if err != nil || r == nil {
		return a, err
	}
	return r, nil
}

func (t *tx) cachedAgent(id string, cache map[string]*domain.Agent) (*domain.Agent, error) {
	if id == "" {
		return nil, nil
	}
	if a, ok := cache[id]; ok {
		return a, nil
	}
	a, err := t.getAgent(id)
	if err != nil {
		return nil, err
	}
	cache[id] = a
	return a, nil
}

// deliver is the binder: every entry written past after is matched against
// its session's actor-target bindings and delivered as one inbox message
// per (binding, entry), in entry order.
func (t *tx) deliver(after int64, node string) error { return t.deliverTo(after, node, nil) }

// deliverTo is deliver, for one binding when only is set.
func (t *tx) deliverTo(after int64, node string, only *domain.Binding) error {
	entries, err := t.entriesAfter(after)
	if err != nil || len(entries) == 0 {
		return err
	}
	bySession := map[string][]*domain.Binding{}
	if only != nil {
		bySession[only.Session] = []*domain.Binding{only}
	} else {
		sessions := map[string]bool{}
		for _, e := range entries {
			sessions[e.session] = true
		}
		for sid := range sessions {
			bs, err := t.bindings(`session_id = ? AND target_actor <> ''`, sid)
			if err != nil {
				return err
			}
			bySession[sid] = bs
		}
	}
	cache := map[string]*domain.Agent{}
	moved := map[string]*domain.Binding{}
	var woken []*domain.Agent
	wokenSet := map[string]bool{}
	for _, e := range entries {
		binds := bySession[e.session]
		if len(binds) == 0 {
			continue
		}
		src, err := t.cachedAgent(e.Source, cache)
		if err != nil {
			return err
		}
		root, err := t.rootOf(src, cache)
		if err != nil {
			return err
		}
		for _, b := range binds {
			if e.Pos <= b.Position {
				continue
			}
			target, err := t.getAgent(b.Target.Actor) // fresh: a close in this write counts
			if err != nil {
				return err
			}
			if target == nil || target.Status == domain.AgentClosed {
				continue
			}
			depth, ok := domain.MatchBinding(*b, e.BoundEntry, src, root)
			if !ok {
				continue
			}
			m := domain.DeliveryMessage(*b, e.BoundEntry, src, depth)
			var n int
			if err := t.QueryRow(`SELECT count(*) FROM message WHERE session_id = ? AND message_id = ? AND via IS NOT NULL`, m.SessionID, m.ID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				if _, err := t.insertMessage(m, e.At); err != nil {
					return err
				}
				if !wokenSet[target.ID] {
					wokenSet[target.ID] = true
					woken = append(woken, target)
				}
			}
			b.Position = e.Pos
			moved[b.ID] = b
		}
	}
	ids := make([]string, 0, len(moved))
	for id := range moved {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, err := t.Exec(`UPDATE binding SET position = max(position, ?) WHERE id = ?`, moved[id].Position, id); err != nil {
			return err
		}
	}
	sort.Slice(woken, func(i, j int) bool { return woken[i].ID < woken[j].ID })
	for _, a := range woken {
		t.notifyWork(domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID, NodeHint: node})
	}
	return nil
}

// ListBindings implements domain.CoordinationStore.
func (s *Store) ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error) {
	var out []domain.Binding
	err := s.run(ctx, "ListBindings", func(t *tx) error {
		if _, ok, err := t.getSession(sessionID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("session", sessionID)
		}
		bs, err := t.bindings(`session_id = ?`, sessionID)
		if err != nil {
			return err
		}
		for _, b := range bs {
			out = append(out, *b)
		}
		return nil
	})
	return out, err
}

// StreamBacklog implements domain.CoordinationStore: the rows the query
// admits, in position order, each matched to its session's stream
// bindings in Go (the first by id that matches), each one's Prev its
// binding's previous row (streamPrev). One session's rows are read actor
// by actor, only the actors a stream binding can carry, each a seek of an
// index by actor and position, merged by position (sessionRows); every
// session's (the sweeper's) by position. With a limit the rows are read a
// chunk at a time, so a page reads about as many rows as it returns.
func (s *Store) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	var out []domain.StreamEntry
	err := s.run(ctx, "StreamBacklog", func(t *tx) error {
		out = nil
		m := newStreamMatcher(t)
		last := map[string]int64{} // a binding's last row in out
		// take matches e and keeps it when a stream of the query carries
		// it; full says the limit is reached
		take := func(e boundEntry) (bool, error) {
			b, err := m.of(e)
			if err != nil || b == nil || (q.Stream != "" && b.Target.Stream != q.Stream) || q.Skips(b.ID) {
				return false, err
			}
			prev, err := t.streamPrev(m, b, e.Pos, last, q)
			if err != nil {
				return false, err
			}
			last[b.ID] = e.Pos
			out = append(out, domain.StreamEntry{Binding: b.ID, SessionID: b.Session, Stream: b.Target.Stream, Pos: e.Pos, Kind: e.Type,
				Payload: e.Body, For: e.For, TraceContext: e.Trace, CreatedAt: e.At, Prev: prev})
			return q.Limit > 0 && len(out) >= q.Limit, nil
		}
		if q.Session != "" {
			return t.sessionRows(m, q, take)
		}
		after := q.After
		for {
			sel, chunk := streamBacklogQuery(q, after)
			rows, err := t.streamRows(sel, chunk...)
			if err != nil {
				return err
			}
			for _, e := range rows {
				after = e.Pos
				if full, err := take(e); err != nil || full {
					return err
				}
			}
			if q.Limit <= 0 || len(rows) < q.Limit {
				return nil
			}
		}
	})
	return out, err
}

// sessionRows hands take the rows of q's session in position order: each
// actor a stream binding of the session can carry is read by its own seek
// (streamActorQuery, a chunk of q.Limit rows at a time), and the actors'
// rows are merged by position, so the read costs what it returns and
// never a sort of the session's rows; an actor no stream carries is not
// read at all.
func (t *tx) sessionRows(m *streamMatcher, q domain.StreamQuery, take func(boundEntry) (bool, error)) error {
	type actor struct {
		id    string
		buf   []boundEntry
		after int64
		done  bool
	}
	ids, err := m.agentsOf(q.Session)
	if err != nil {
		return err
	}
	gs, err := m.streamsOf(q.Session)
	if err != nil {
		return err
	}
	var actors []*actor
	for _, id := range ids {
		for _, b := range gs {
			carried, err := m.carries(b, id)
			if err != nil {
				return err
			}
			if carried {
				actors = append(actors, &actor{id: id, after: q.After})
				break
			}
		}
	}
	for {
		var next *actor
		for _, a := range actors {
			if len(a.buf) == 0 && !a.done {
				sel, args := streamActorQuery(q, a.id, a.after)
				rows, err := t.streamRows(sel, args...)
				if err != nil {
					return err
				}
				a.buf, a.done = rows, q.Limit <= 0 || len(rows) < q.Limit
				if len(rows) > 0 {
					a.after = rows[len(rows)-1].Pos
				}
			}
			if len(a.buf) > 0 && (next == nil || a.buf[0].Pos < next.buf[0].Pos) {
				next = a
			}
		}
		if next == nil {
			return nil
		}
		e := next.buf[0]
		next.buf = next.buf[1:]
		if full, err := take(e); err != nil || full {
			return err
		}
	}
}

// streamBacklogQuery is StreamBacklog's statement for every session's
// rows after position after (the sweeper's), and its arguments: a chunk
// of q.Limit rows when it has one. Without Delivered it seeks the rows a
// stream has yet to be given in position order by the partial index that
// holds only them (outbox_unpumped_pos_idx), named, since the store runs
// no ANALYZE and a planner with no statistics walks the outbox's key for
// the order, every session's delivered rows with it: outbox_read's own
// definition (outboxReadSelect, outboxReadJoins) with the index named, as
// INDEXED BY needs a table. Not the per-actor
// index over the same rows (outbox_unpumped_agent_pos_idx, the pump's
// read of one session): read from it, this read sorts the whole backlog
// (docs/read-write.md §4.6, the outage shape).
func streamBacklogQuery(q domain.StreamQuery, after int64) (string, []any) {
	where, args := streamWhere(q)
	view := `outbox_read`
	if !q.Delivered {
		view = `(` + outboxReadSelect + ` INDEXED BY outbox_unpumped_pos_idx` + outboxReadJoins + `)`
	}
	sel := `SELECT ` + streamRowCols + ` FROM ` + view + ` e JOIN agent a ON a.id = e.agent_id WHERE ` + where + ` AND e.pos > ? ORDER BY e.pos`
	args = append(args, after)
	if q.Limit > 0 {
		sel += ` LIMIT ?`
		args = append(args, q.Limit)
	}
	return sel, args
}

// streamActorQuery is StreamBacklog's statement for one actor's rows
// after position after, and its arguments: a seek of the index by actor
// and position (outbox_unpumped_agent_pos_idx for the backlog,
// outbox_agent_pos_idx with Delivered), a chunk of q.Limit rows when it
// has one.
func streamActorQuery(q domain.StreamQuery, agent string, after int64) (string, []any) {
	where, args := streamWhere(q)
	sel := `SELECT ` + streamRowCols + ` FROM outbox_read e JOIN agent a ON a.id = e.agent_id WHERE e.agent_id = ? AND ` + where + ` AND e.pos > ? ORDER BY e.pos`
	args = append(append([]any{agent}, args...), after)
	if q.Limit > 0 {
		sel += ` LIMIT ?`
		args = append(args, q.Limit)
	}
	return sel, args
}

// streamWhere is what a stream read asks of a row besides its position:
// never For none, not yet delivered without Delivered, older than
// OlderThan; the first two as literals, not arguments, so the plan may use
// the partial indexes by actor and position (outbox_agent_pos_idx,
// outbox_unpumped_agent_pos_idx).
func streamWhere(q domain.StreamQuery) (string, []any) {
	where := `e.for_whom <> '` + string(domain.ForNone) + `'`
	var args []any
	if !q.Delivered {
		where += ` AND e.pumped_at IS NULL AND NOT e.uncarried`
	}
	if !q.OlderThan.IsZero() {
		where += ` AND e.created_at < ?`
		args = append(args, ns(q.OlderThan))
	}
	return where, args
}

// streamRowCols is what a stream read selects of an outbox row (from
// outbox_read e joined to its agent a).
const streamRowCols = `e.pos, e.agent_id, a.session_id, e.kind, e.payload, e.for_whom, e.trace_context, e.created_at, e.rekey`

// streamRows reads outbox rows selected as streamRowCols into matchable
// entries, the payload rekeyed as every read does.
func (t *tx) streamRows(query string, args ...any) ([]boundEntry, error) {
	rows, err := t.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []boundEntry
	for rows.Next() {
		var e boundEntry
		var payload, rekey sql.NullString
		var forWhom string
		var at int64
		if err := rows.Scan(&e.Pos, &e.Source, &e.session, &e.Type, &payload, &forWhom, &e.Trace, &at, &rekey); err != nil {
			return nil, err
		}
		body, err := rekeyed(rawOf(payload), rekey)
		if err != nil {
			return nil, err
		}
		e.Entry, e.Body, e.For, e.At = domain.BoundOutbox, body, domain.EntryFor(forWhom), fromNS(at)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

// streamMatcher finds the stream binding that carries an outbox row: its
// session's stream bindings by id, the first that matches
// (domain.MatchBinding), the agents read once.
type streamMatcher struct {
	t       *tx
	cache   map[string]*domain.Agent
	streams map[string][]*domain.Binding
	agents  map[string][]string // a session's actors, for the backward search
	// checks is, per binding, how far the read has verified that no
	// delivered row of the actors the binding can carry lies above the
	// binding's first previous row in the read (prevCheck)
	checks map[string]*prevCheck
}

func newStreamMatcher(t *tx) *streamMatcher {
	return &streamMatcher{t: t, cache: map[string]*domain.Agent{}, streams: map[string][]*domain.Binding{}, agents: map[string][]string{}, checks: map[string]*prevCheck{}}
}

// of is the stream binding that carries e, nil for none.
func (m *streamMatcher) of(e boundEntry) (*domain.Binding, error) {
	gs, err := m.streamsOf(e.session)
	if err != nil {
		return nil, err
	}
	src, err := m.t.cachedAgent(e.Source, m.cache)
	if err != nil {
		return nil, err
	}
	root, err := m.t.rootOf(src, m.cache)
	if err != nil {
		return nil, err
	}
	for _, b := range gs {
		if _, ok := domain.MatchBinding(*b, e.BoundEntry, src, root); ok {
			return b, nil
		}
	}
	return nil, nil
}

// streamPrevQuery is one step of the backward search for a row's prev
// and its arguments: one actor's outbox rows below before and above low,
// the nearest first, a chunk at a time (a seek of outbox_agent_pos_idx).
func streamPrevQuery(agent string, before, low int64) (string, []any) {
	return `SELECT ` + streamRowCols + ` FROM outbox_read e JOIN agent a ON a.id = e.agent_id
		WHERE e.agent_id = ? AND e.pos < ? AND e.pos > ? AND e.for_whom <> '` + string(domain.ForNone) + `' ORDER BY e.pos DESC LIMIT ?`,
		[]any{agent, before, low, streamPrevChunk}
}

// streamPrevChunk is how many rows one step of the backward search reads.
const streamPrevChunk = 64

// streamPrev is the position of binding b's row before pos (0 for none):
// the stream's previous row, delivered or not. last holds b's previous row
// in the read so far; it is the answer when the read's filters could not
// have left a row of b out between it and pos. With Delivered and no age
// bound every row of b after the query's position is read. Without
// Delivered the read leaves the delivered rows out, and they do not all lie
// at or below the binding's position (a binding made with history has
// position 0 and takes over rows other bindings delivered); with an age
// bound (the sweeper's) it leaves out the rows not yet old enough. So the
// answer is last only when no actor b can carry has a row the read left out
// between it and pos (cleanBelow: a statement for each window of positions
// the read has reached, never the actor's rows beyond them); otherwise each actor of
// the session the binding can carry is searched backward from pos (a seek of outbox_agent_pos_idx), down to the
// best row found so far, or to that row of the read.
func (t *tx) streamPrev(m *streamMatcher, b *domain.Binding, pos int64, last map[string]int64, q domain.StreamQuery) (int64, error) {
	low, ok := last[b.ID]
	if ok {
		if q.Delivered && q.OlderThan.IsZero() {
			return low, nil
		}
		clean, err := t.cleanBelow(m, b, low, pos, q)
		if err != nil {
			return 0, err
		}
		if clean {
			return low, nil
		}
	}
	agents, err := m.agentsOf(b.Session)
	if err != nil {
		return 0, err
	}
	for _, id := range agents {
		carried, err := m.carries(b, id)
		if err != nil {
			return 0, err
		}
		if !carried {
			continue
		}
		before := pos
		for found := false; !found; {
			sel, args := streamPrevQuery(id, before, low)
			rows, err := t.streamRows(sel, args...)
			if err != nil {
				return 0, err
			}
			for _, e := range rows {
				before = e.Pos
				got, err := m.of(e)
				if err != nil {
					return 0, err
				}
				if got != nil && got.ID == b.ID {
					low, found = e.Pos, true // the rows below it need not be read, of any actor
					break
				}
			}
			if len(rows) < streamPrevChunk {
				break
			}
		}
	}
	return low, nil
}

// streamsOf is the session's stream bindings by id, read once.
func (m *streamMatcher) streamsOf(session string) ([]*domain.Binding, error) {
	if gs, ok := m.streams[session]; ok {
		return gs, nil
	}
	gs, err := m.t.bindings(`session_id = ? AND target_stream <> ''`, session)
	if err != nil {
		return nil, err
	}
	m.streams[session] = gs
	return gs, nil
}

// agentsOf is the ids of the session's actors, read once, in one read of
// the columns a match reads (domain.MatchBinding: the actor's place, its
// definition and its modules), kept in the cache for the matches.
func (m *streamMatcher) agentsOf(session string) ([]string, error) {
	if ids, ok := m.agents[session]; ok {
		return ids, nil
	}
	rows, err := m.t.Query(`SELECT id, session_id, parent_id, path, definition_urn, modules FROM agent WHERE session_id = ? ORDER BY id`, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var a domain.Agent
		var modules string
		if err := rows.Scan(&a.ID, &a.SessionID, &a.ParentID, &a.Path, &a.DefinitionURN, &modules); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(modules), &a.Modules); err != nil {
			return nil, fmt.Errorf("decode modules: %w", err)
		}
		ids = append(ids, a.ID)
		if _, ok := m.cache[a.ID]; !ok {
			m.cache[a.ID] = &a
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	m.agents[session] = ids
	return ids, nil
}

// carries says binding b can carry some row of actor id: an entry of a
// type b matches passes MatchBinding for it (what is left is the actor's
// place under what b watches, which no row of it changes).
func (m *streamMatcher) carries(b *domain.Binding, id string) (bool, error) {
	src, err := m.t.cachedAgent(id, m.cache)
	if err != nil || src == nil {
		return false, err
	}
	root, err := m.t.rootOf(src, m.cache)
	if err != nil {
		return false, err
	}
	probe := domain.BoundEntry{Source: id, Entry: domain.BoundOutbox, Type: "entry"}
	if len(b.Types) > 0 {
		probe.Type = b.Types[0]
		if k, ok := strings.CutPrefix(b.Types[0], domain.TypeHeard+":"); ok {
			probe.Type, probe.Body = domain.TypeHeard, json.RawMessage(`{"type":`+strconv.Quote(k)+`}`)
		}
	}
	_, ok := domain.MatchBinding(*b, probe, src, root)
	return ok, nil
}

// MarkDelivered implements domain.CoordinationStore.
func (s *Store) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	return s.run(ctx, "MarkDelivered", func(t *tx) error {
		bs, err := t.bindings(`id = ?`, bindingID)
		if err != nil {
			return err
		}
		if len(bs) == 0 {
			return domain.NotFound("binding", bindingID)
		}
		if _, err := t.Exec(`UPDATE outbox_event SET pumped_at = ? WHERE pos = ? AND pumped_at IS NULL`, ns(now), pos); err != nil {
			return err
		}
		_, err = t.Exec(`UPDATE binding SET position = max(position, ?) WHERE id = ?`, pos, bindingID)
		return err
	})
}

// OutsideSince implements domain.CoordinationStore: the stream's rows (as
// StreamBacklog matches them, delivered or not), the posts from outside
// and the session's participant facts, merged by position.
func (s *Store) OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	var out []domain.OutsideEntry
	err := s.run(ctx, "OutsideSince", func(t *tx) error {
		if _, ok, err := t.getSession(sessionID); err != nil {
			return err
		} else if !ok {
			return domain.NotFound("session", sessionID)
		}
		var err error
		out, err = t.outsideSince(sessionID, afterPos, limit)
		return err
	})
	return out, err
}

// outsideSinceQuery is outsideSince's read of a session's outbox rows past a
// position (arguments: the session, the position). For none is a literal, not
// an argument, so the plan reads outbox_agent_pos_idx, a partial index
// (for_whom <> '@none'), by what the statement says and not by the value
// SQLite happens to see bound at prepare. The literal is domain.ForNone, a
// constant of the domain and never input, so building it into the text is safe.
const outsideSinceQuery = `SELECT e.pos, e.agent_id, e.kind, e.payload, e.for_whom, e.created_at, e.rekey
			FROM outbox_read e JOIN agent a ON a.id = e.agent_id
			WHERE a.session_id = ? AND e.pos > ? AND e.for_whom <> '` + string(domain.ForNone) + `' ORDER BY e.pos`

// outsideChunk is how many outbox rows one statement of outsideSince reads when
// it is cut to a page.
const outsideChunk = 256

// outsideSince is OutsideSince's read, in t.
func (t *tx) outsideSince(sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	var out []domain.OutsideEntry
	err := func() error {
		// the outbox rows are cut to a page here, in chunks: a row counts only when
		// a binding of the session carries it (decided below, in Go), so a page of
		// limit rows reads chunks of outsideChunk rows until it holds limit that
		// count or the rows end; the posts and facts below are cut by their own
		// statements. Reading the page, never the session's whole history.
		gs, err := t.bindings(`session_id = ? AND target_stream <> ''`, sessionID)
		if err != nil {
			return err
		}
		cache := map[string]*domain.Agent{}
		q, cursor, emitted := outsideSinceQuery, afterPos, 0
		if limit > 0 {
			q += ` LIMIT ` + strconv.Itoa(outsideChunk)
		}
		for {
			rows, err := t.Query(q, sessionID, cursor)
			if err != nil {
				return err
			}
			var entries []domain.BoundEntry
			for rows.Next() {
				var e domain.BoundEntry
				var payload, rekey sql.NullString
				var forWhom string
				var at int64
				if err := rows.Scan(&e.Pos, &e.Source, &e.Type, &payload, &forWhom, &at, &rekey); err != nil {
					rows.Close()
					return err
				}
				body, err := rekeyed(rawOf(payload), rekey)
				if err != nil {
					rows.Close()
					return err
				}
				e.Entry, e.Body, e.For, e.At = domain.BoundOutbox, body, domain.EntryFor(forWhom), fromNS(at)
				entries = append(entries, e)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, e := range entries {
				src, err := t.cachedAgent(e.Source, cache)
				if err != nil {
					return err
				}
				root, err := t.rootOf(src, cache)
				if err != nil {
					return err
				}
				for _, b := range gs { // by id: the first that matches
					if _, ok := domain.MatchBinding(*b, e, src, root); ok {
						out = append(out, domain.OutsideEntry{Pos: e.Pos, Entry: domain.OutsideEmitted, Agent: e.Source, Kind: e.Type,
							Payload: e.Body, For: e.For, At: e.At})
						emitted++
						break
					}
				}
			}
			if limit == 0 || len(entries) < outsideChunk || emitted >= limit {
				break
			}
			cursor = entries[len(entries)-1].Pos
		}
		msgs, err := t.messagesPage(limit, `session_id = ? AND seq > ? AND from_agent = '' AND via IS NULL AND kind IN (?, ?)`,
			sessionID, afterPos, string(domain.KindUserMsg), string(domain.KindClientEvent))
		if err != nil {
			return err
		}
		for _, m := range msgs {
			out = append(out, domain.OutsideEntry{Pos: m.Seq, Entry: domain.OutsidePosted, Agent: m.ToAgent, Kind: string(m.Kind),
				Payload: append(json.RawMessage(nil), m.Payload...), At: m.CreatedAt, Speaker: domain.CloneSpeaker(m.Speaker), MessageID: m.ID})
		}
		facts, err := t.eventRowsKinds(sessionID, domain.SessionFactTypes(), afterPos, limit)
		if err != nil {
			return err
		}
		for _, f := range facts {
			if f.FromAgent != "" {
				continue
			}
			out = append(out, domain.OutsideEntry{Pos: f.Pos, Entry: domain.OutsideFact, Kind: f.Kind, Payload: f.Payload, At: f.At})
		}
		// by position alone: a session's message seq, outbox pos and ledger_event pos
		// come from the one ledger position (nextPos), so no two rows of the three
		// kinds share one, and the cursor is a position: a tie could not be paged
		// whatever the order (coordtest OutsidePositionsAreUniqueAcrossKinds)
		sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
		if limit > 0 && len(out) > limit {
			out = out[:limit]
		}
		return nil
	}()
	return out, err
}

// prevCheckWindow is how many positions past a row one statement of the
// check looks: wide enough that a page of the pump's read (500 rows, a
// position each, among the rows other actors and sessions take between)
// asks for one or two statements, narrow enough that a statement never walks
// more than that many positions of one actor's rows, whatever its backlog:
// the check's cost is the positions the read reaches, never the rows
// beyond them (a pump behind after an outage reads page after page of a
// backlog, each of which would otherwise walk all that remained of it).
const prevCheckWindow = 2048

// prevCheck is one binding's check in one read. The read asks, for a row at
// pos whose previous row of the binding in the read is low, whether any
// actor the binding can carry has a delivered row in (low, pos): a
// delivered row is one the read left out, and then low is not the stream's
// previous row. The check verifies contiguous windows of positions,
// (from, upTo], from being the binding's first previous row in the read
// (the first low it asked about), each window starting where the one
// before ended. A row at pos is covered when pos <= upTo: every low
// asked about is at or above from (the read's rows ascend), so (low, pos)
// lies inside (from, upTo]. dirty is a window that held a delivered row (it
// may lie above pos; the check does not tell): every later row of the
// binding in the read seeks, as a row with no shortcut does.
type prevCheck struct {
	actors string // the actors the binding can carry, a JSON array of ids
	upTo   int64
	dirty  bool
}

// cleanBelow says no actor binding b can carry has a row q's filters left
// out of the read (delivered without Delivered, not yet older than an age
// bound: noneLeftOutBetween) with an audience in (low, pos), by the windows
// above: for a row past what is
// verified, one statement over (upTo, pos+prevCheckWindow], upTo starting
// at low.
func (t *tx) cleanBelow(m *streamMatcher, b *domain.Binding, low, pos int64, q domain.StreamQuery) (bool, error) {
	c := m.checks[b.ID]
	if c == nil {
		ids, err := m.agentsOf(b.Session)
		if err != nil {
			return false, err
		}
		var carried []string
		for _, id := range ids {
			ok, err := m.carries(b, id)
			if err != nil {
				return false, err
			}
			if ok {
				carried = append(carried, id)
			}
		}
		list, err := json.Marshal(carried)
		if err != nil {
			return false, err
		}
		c = &prevCheck{actors: string(list), upTo: low}
		m.checks[b.ID] = c
	}
	if c.dirty {
		return false, nil
	}
	if pos > c.upTo {
		var leftOut int64 // 1 when one is
		to := pos + prevCheckWindow
		sel, args := noneLeftOutBetween(q, c.actors, c.upTo, to)
		if err := t.QueryRow(sel, args...).Scan(&leftOut); err != nil {
			return false, err
		}
		if leftOut != 0 {
			c.dirty = true
			return false, nil
		}
		c.upTo = to
	}
	return true, nil
}

// noDeliveredBetweenSQL: ?1 the actors (a JSON array of ids), ?2 and ?3 the
// positions; 1 when any of the actors has a delivered row with an audience
// in (?2, ?3]. Each actor is one seek of outbox_agent_pos_idx between the
// two positions that stops at the first delivered row, at most the actor's
// rows in the window.
const noDeliveredBetweenSQL = `SELECT coalesce(max(EXISTS (SELECT 1 FROM outbox_event o
	WHERE o.agent_id = j.value AND o.pos > ?2 AND o.pos <= ?3 AND o.pumped_at IS NOT NULL AND o.for_whom <> '` + string(domain.ForNone) + `')), 0)
	FROM json_each(?1) j`

// noneLeftOutBetween is the window's statement for what q's filters leave
// out of the read: a delivered row without Delivered (noDeliveredBetweenSQL),
// a row not yet older than OlderThan (?4) with a bound, either for the
// sweeper's read, which has both (K-32: the age bound turned the shortcut
// off, and the read of 500 searched each row's prev, 92% of its time).
// Without either nothing is left out and the caller asks nothing.
func noneLeftOutBetween(q domain.StreamQuery, actors string, from, to int64) (string, []any) {
	if q.OlderThan.IsZero() {
		return noDeliveredBetweenSQL, []any{actors, from, to}
	}
	left := `o.created_at >= ?4`
	if !q.Delivered {
		left = `(o.pumped_at IS NOT NULL OR o.created_at >= ?4)`
	}
	return `SELECT coalesce(max(EXISTS (SELECT 1 FROM outbox_event o
	WHERE o.agent_id = j.value AND o.pos > ?2 AND o.pos <= ?3 AND ` + left + ` AND o.for_whom <> '` + string(domain.ForNone) + `')), 0)
	FROM json_each(?1) j`, []any{actors, from, to, ns(q.OlderThan)}
}
