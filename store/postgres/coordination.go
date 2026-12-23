package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/domain"
)

// CoordinationStore is domain.CoordinationStore on Postgres. Every invariant
// lives in the stored procedures in sql/002_procs.sql; this type marshals
// arguments, scans rows, maps errors, and relays LISTEN/NOTIFY. It holds no
// coordination logic of its own.
type CoordinationStore struct {
	pool *pgxpool.Pool
	// attempts and backoff bound the retry of a call the server aborted to
	// break a conflict (deadlock, serialization failure; see retry).
	attempts int
	backoff  func(attempt int) time.Duration
	log      atomic.Pointer[slog.Logger]
	// ping is how the watches' listeners notice a half-open connection
	// (domain.ListenerPing; the default timers when no option sets it).
	ping domain.ListenerPing
	// betweenLedgerReads is a test's hook between LedgerSince's statements
	// (nil outside tests).
	betweenLedgerReads func()
	// watchHook is a test's: handed the mailbox of every work watch opened
	// (nil outside tests), so it can wait on the pump's end (Done).
	watchHook func(*domain.NoticeMailbox)
	// betweenSnapshotReads is a test's hook between SessionSnapshot's
	// statements (nil outside tests): it starts a write and returns a
	// channel the read waits on.
	betweenSnapshotReads func() <-chan struct{}
}

// Option configures a CoordinationStore.
type Option func(*CoordinationStore)

// WithAttempts sets how many times a call the server aborted to break a
// conflict (domain.CodeStoreRetry) is made before the error surfaces; 1
// turns the retry off. The default is 5.
func WithAttempts(n int) Option {
	return func(s *CoordinationStore) {
		if n >= 1 {
			s.attempts = n
		}
	}
}

// WithBackoff sets the wait before each retried attempt (attempt is the
// one that failed, from 1); the default is full jitter under a doubling
// ceiling from 4ms. A test passes one that returns 0.
func WithBackoff(f func(attempt int) time.Duration) Option {
	return func(s *CoordinationStore) {
		if f != nil {
			s.backoff = f
		}
	}
}

// WithListenerPing sets the triggers of the watches' pings (K-64): each
// watch's loop pings its own connection once per tick under a deadline, and
// a failed or late ping ends the watch as a lost connection does. The
// default is a tick every second (the node's default poll interval) and a deadline of 5 s; a test passes triggers
// it fires itself.
func WithListenerPing(p domain.ListenerPing) Option {
	return func(s *CoordinationStore) { s.ping = p.OrDefault() }
}

// WithLogger is where the store's warnings go (a retried call); the default
// is slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(s *CoordinationStore) { s.SetLogger(l) }
}

// SetLogger replaces the logger; the composition root calls it once its
// telemetry exists, which is after the stores are opened.
func (s *CoordinationStore) SetLogger(l *slog.Logger) {
	if l != nil {
		s.log.Store(l)
	}
}

func (s *CoordinationStore) logger() *slog.Logger {
	if l := s.log.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// NewCoordinationStore wraps a pool whose database has been migrated (see
// Migrate). It pings once so a misconfigured pool fails at construction.
func NewCoordinationStore(ctx context.Context, pool *pgxpool.Pool, opts ...Option) (*CoordinationStore, error) {
	if pool == nil {
		return nil, domain.Internal("postgres: nil pool", nil)
	}
	if err := pool.Ping(ctx); err != nil {
		return nil, mapErr(ctx, err)
	}
	s := &CoordinationStore{pool: pool, attempts: retryAttempts, backoff: retryBackoff, ping: domain.ListenerPing{}.OrDefault()}
	for _, o := range opts {
		o(s)
	}
	return s, nil
}

var _ domain.CoordinationStore = (*CoordinationStore)(nil)

// Pool is the node's pool, for a resource module's own tables beside the
// kernel's (its own migration, its own transactions).
func (s *CoordinationStore) Pool() *pgxpool.Pool { return s.pool }

const watchBuffer = 256

// Column lists, in the order the scan functions expect.
const (
	sessionCols = "id, app, release_version, status, grants, labels, params, created_at, closed_at, meter, coalesce(external_id, ''), coalesce(entry_agent, ''), caps, forked_from, participants, revision, partition, partition_mode, build, manifest, archive, successor, predecessor, kind, placement, clock_offset_ms, outcome, origin_app, origin_partition"
	agentCols   = "id, session_id, parent_id, path, definition_urn, modules, status, state, epoch, " +
		"lease_holder, lease_expires_at, last_turn_at, turn_count, failed_turns, max_lifetime_at, created_at, closed_at, meter, idle_secs, granted, caps, subtree, " +
		"name, state_release, instance_key, ledger_head, projection, closed_pos, final_epoch, principal_kind, principal_participant, " +
		"spawned_session_step, last_session_step, initial_projection"
	messageCols = "seq, message_id, session_id, to_agent, from_agent, kind, payload, deliver_at, " +
		"trace_context, created_at, processed_at, processed_epoch, processed_pos, via, speaker, withdrawn"
	stepCols    = "agent_id, epoch, step, entries, processed, final, committed_at, meter, pos, notes, session_step, projection"
	bindingCols = "id, session_id, source_kind, source_actor, source_definition, descendants, source_roles, types, " +
		"target_actor, target_stream, made, position, created_pos"
)

// prefixed qualifies every column in cols with prefix.
func prefixed(prefix, cols string) string {
	parts := strings.Split(cols, ", ")
	for i := range parts {
		parts[i] = prefix + parts[i]
	}
	return strings.Join(parts, ", ")
}

var claimCols = "c.claimed, c.evicted_from, " + prefixed("(c.agent_row).", agentCols)

// ---- sessions -------------------------------------------------------------

func (s *CoordinationStore) CreateSession(ctx context.Context, ses domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	if err := domain.RowsPlaced(ses.ID, roots, bindings); err != nil {
		return err
	}
	if _, err := domain.ParseSessionKind(string(ses.Kind)); err != nil {
		return err
	}
	if ses.Predecessor != "" {
		if err := domain.PlacedWith(ses.ID, ses.Predecessor, "id"); err != nil {
			return err
		}
	}
	binds, err := toBindingsJSON(bindings)
	if err != nil {
		return err
	}
	rootsJSON := make([]agentJSON, 0, len(roots))
	for _, a := range roots {
		rootsJSON = append(rootsJSON, toAgentJSON(a))
	}
	bootsJSON := make([]messageJSON, 0, len(boots))
	for _, m := range boots {
		bootsJSON = append(bootsJSON, toMessageJSON(m))
	}
	return s.retry(ctx, "create session", func() error {
		_, err := s.pool.Exec(ctx, `SELECT create_session($1::jsonb, $2::jsonb, $3::jsonb, $4::jsonb)`,
			mustJSON(toSessionJSON(ses)), mustJSON(rootsJSON), mustJSON(bootsJSON), mustJSON(binds))
		return mapErr(ctx, err)
	})
}

// EnsureRootInstance implements domain.CoordinationStore (model.md §4
// "Route modes") with the ensure_root_instance proc.
func (s *CoordinationStore) EnsureRootInstance(ctx context.Context, inst domain.RootInstance, now time.Time) (domain.Agent, bool, error) {
	if err := domain.RowsPlaced(inst.Agent.SessionID, []domain.Agent{inst.Agent}, inst.Bindings); err != nil {
		return domain.Agent{}, false, err
	}
	binds, err := toBindingsJSON(inst.Bindings)
	if err != nil {
		return domain.Agent{}, false, err
	}
	var out domain.Agent
	var created bool
	err = s.retry(ctx, "ensure root instance", func() error {
		row := s.pool.QueryRow(ctx, `SELECT e.created, `+prefixed("(e.agent_row).", agentCols)+`
			FROM ensure_root_instance($1::jsonb, $2, $3::jsonb, $4::jsonb, $5) e`,
			mustJSON(toAgentJSON(inst.Agent)), inst.Definition, mustJSON(toMessageJSON(inst.Boot)), mustJSON(binds), now)
		return mapErr(ctx, scanAgentInto(row, &out, &created))
	})
	if err != nil {
		return domain.Agent{}, false, err
	}
	return out, created, nil
}

func (s *CoordinationStore) GetSession(ctx context.Context, id string) (domain.Session, error) {
	ses, err := scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM session WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Session{}, domain.NotFound("session", id)
	}
	if err != nil {
		return domain.Session{}, mapErr(ctx, err)
	}
	return ses, nil
}

// ListPartitions implements domain.CoordinationStore.
func (s *CoordinationStore) ListPartitions(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT s.partition, count(*)::int, (count(*) FILTER (WHERE s.status = 'running'))::int,
		       greatest(max(s.created_at), max(t.last_turn)),
		       coalesce((SELECT r.id FROM session r WHERE r.app = $1 AND r.partition = s.partition AND r.status = 'running' AND r.forked_from IS NULL AND r.kind = 'live'
		                  ORDER BY r.created_at DESC, r.id DESC LIMIT 1), '')
		  FROM session s
		  LEFT JOIN LATERAL (SELECT max(a.last_turn_at) AS last_turn FROM agent a WHERE a.session_id = s.id) t ON true
		 WHERE s.app = $1 AND s.partition <> ''
		 GROUP BY s.partition ORDER BY s.partition`, app)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.PartitionSummary, error) {
		var p domain.PartitionSummary
		err := r.Scan(&p.Partition, &p.Sessions, &p.Running, &p.LastActivity, &p.RunningSession)
		p.LastActivity = p.LastActivity.UTC()
		return p, err
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	if out == nil {
		out = []domain.PartitionSummary{}
	}
	return out, nil
}

// SetCaps implements domain.CoordinationStore through set_caps.
func (s *CoordinationStore) SetCaps(ctx context.Context, sessionID, agentID string, caps []domain.Cap) error {
	if err := domain.ValidateCaps(caps, agentID == "", "caps"); err != nil {
		return err
	}
	if caps == nil {
		caps = []domain.Cap{}
	}
	return s.retry(ctx, "set caps", func() error {
		_, err := s.pool.Exec(ctx, `SELECT set_caps($1, $2, $3::jsonb)`, sessionID, agentID, mustJSON(caps))
		return mapErr(ctx, err)
	})
}

func (s *CoordinationStore) ListAgents(ctx context.Context, sessionID string) ([]domain.Agent, error) {
	return listAgents(ctx, s.pool, sessionID)
}

// listAgents is ListAgents's read on q.
func listAgents(ctx context.Context, q querier, sessionID string) ([]domain.Agent, error) {
	rows, err := q.Query(ctx, `SELECT `+prefixed("a.", agentCols)+` FROM list_agents($1) a`, sessionID)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Agent, error) { return scanAgent(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

func (s *CoordinationStore) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	a, err := scanAgent(s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agent WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Agent{}, domain.NotFound("agent", id)
	}
	if err != nil {
		return domain.Agent{}, mapErr(ctx, err)
	}
	return a, nil
}

// ---- messages -------------------------------------------------------------

func (s *CoordinationStore) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	if err := domain.CheckMessageID(m); err != nil {
		return 0, false, err
	}
	var seq int64
	var stored bool
	err := s.retry(ctx, "insert message", func() error {
		return mapErr(ctx, s.pool.QueryRow(ctx, `SELECT seq, stored FROM insert_message($1::jsonb, $2)`, mustJSON(toMessageJSON(m)), now).Scan(&seq, &stored))
	})
	if err != nil {
		return 0, false, err
	}
	return seq, stored, nil
}

// MessageByID implements domain.Inbox through message_by_id (one probe of
// message_id_idx).
func (s *CoordinationStore) MessageByID(ctx context.Context, sessionID, id string) (domain.Message, bool, error) {
	var out domain.Message
	var found bool
	err := s.retry(ctx, "message by id", func() error {
		rows, err := s.pool.Query(ctx, `SELECT `+prefixed("m.", messageCols)+` FROM message_by_id($1, $2) m`, sessionID, id)
		if err != nil {
			return mapErr(ctx, err)
		}
		ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Message, error) { return scanMessage(r) })
		if err != nil {
			return mapErr(ctx, err)
		}
		found = len(ms) > 0
		if found {
			out = ms[0]
		}
		return nil
	})
	if err != nil {
		return domain.Message{}, false, err
	}
	return out, found, nil
}

func (s *CoordinationStore) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	return queryDue(ctx, s.pool, agentID, now)
}

// ListBindings implements domain.CoordinationStore through list_bindings.
func (s *CoordinationStore) ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error) {
	return listBindings(ctx, s.pool, sessionID)
}

// listBindings is ListBindings's read on q.
func listBindings(ctx context.Context, q querier, sessionID string) ([]domain.Binding, error) {
	rows, err := q.Query(ctx, `SELECT `+prefixed("b.", bindingCols)+` FROM list_bindings($1) b`, sessionID)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Binding, error) { return scanBinding(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// StreamBacklog implements domain.CoordinationStore through stream_backlog
// (each row's Prev by _stream_prev).
func (s *CoordinationStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	skip := q.Skip
	if skip == nil {
		skip = []string{} // never NULL: the procedures test the list with ANY
	}
	rows, err := s.pool.Query(ctx, `SELECT binding_id, session_id, stream, pos, kind, payload, for_whom, trace_context, created_at, prev
		FROM stream_backlog($1, $2, $3, $4, $5, $6, $7)`, q.Session, q.Stream, q.After, q.Delivered, tsp(q.OlderThan), q.Limit, skip)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.StreamEntry, error) {
		var e domain.StreamEntry
		var payload []byte
		var forWhom string
		if err := r.Scan(&e.Binding, &e.SessionID, &e.Stream, &e.Pos, &e.Kind, &payload, &forWhom, &e.TraceContext, &e.CreatedAt, &e.Prev); err != nil {
			return e, err
		}
		e.Payload, e.For, e.CreatedAt = rawOf(payload), domain.EntryFor(forWhom), e.CreatedAt.UTC()
		return e, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// MarkDelivered implements domain.CoordinationStore through mark_delivered.
func (s *CoordinationStore) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	return s.retry(ctx, "mark delivered", func() error {
		_, err := s.pool.Exec(ctx, `SELECT mark_delivered($1, $2, $3)`, bindingID, pos, now)
		return mapErr(ctx, err)
	})
}

// OutsideSince implements domain.CoordinationStore through outside_since.
func (s *CoordinationStore) OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	return outsideSince(ctx, s.pool, sessionID, afterPos, limit)
}

// outsideSince is OutsideSince's read on q.
func outsideSince(ctx context.Context, q querier, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error) {
	rows, err := q.Query(ctx, `SELECT pos, entry, agent, kind, payload, for_whom, created_at, speaker, message_id FROM outside_since($1, $2, $3)`, sessionID, afterPos, limit)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.OutsideEntry, error) {
		var e domain.OutsideEntry
		var payload []byte
		var forWhom string
		var speaker []byte
		var messageID *string
		if err := r.Scan(&e.Pos, &e.Entry, &e.Agent, &e.Kind, &payload, &forWhom, &e.At, &speaker, &messageID); err != nil {
			return e, err
		}
		if messageID != nil {
			e.MessageID = *messageID
		}
		if len(speaker) > 0 && string(speaker) != "null" {
			var sp domain.Speaker
			if err := json.Unmarshal(speaker, &sp); err != nil {
				return e, err
			}
			e.Speaker = &sp
		}
		e.Payload, e.For, e.At = rawOf(payload), domain.EntryFor(forWhom), e.At.UTC()
		return e, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// querier is what pool and tx have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func queryDue(ctx context.Context, q querier, agentID string, now time.Time) ([]domain.Message, error) {
	rows, err := q.Query(ctx, `SELECT `+prefixed("m.", messageCols)+` FROM due_messages($1, $2) m`, agentID, now)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Message, error) { return scanMessage(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

func queryResume(ctx context.Context, q querier, agentID string, epoch int64) ([]domain.TurnStep, error) {
	rows, err := q.Query(ctx, `SELECT `+prefixed("t.", stepCols)+` FROM resume_steps($1, $2) t`, agentID, epoch)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.TurnStep, error) { return scanStep(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// ---- claims ---------------------------------------------------------------

// claimRow is one row of claim_agent / claim_due_agents.
type claimRow struct {
	claimed bool
	evicted string
	agent   domain.Agent
	dueAt   time.Time // the claim's now; the due batch is read at this instant
}

func scanClaim(r scanner) (claimRow, error) {
	var c claimRow
	var evicted *string
	err := scanAgentInto(r, &c.agent, &c.claimed, &evicted)
	c.evicted = deref(evicted)
	return c, err
}

// fillClaim loads the due batch and resume steps for a won claim
// inside tx.
func fillClaim(ctx context.Context, q querier, c claimRow) (domain.Claim, error) {
	due, err := queryDue(ctx, q, c.agent.ID, c.dueAt)
	if err != nil {
		return domain.Claim{}, err
	}
	resume, err := queryResume(ctx, q, c.agent.ID, c.agent.Epoch)
	if err != nil {
		return domain.Claim{}, err
	}
	return domain.Claim{Agent: c.agent, Due: due, Resume: resume}, nil
}

func (s *CoordinationStore) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (claim domain.Claim, won bool, err error) {
	err = s.retry(ctx, "claim", func() error {
		var err error
		claim, won, err = s.claimAgent(ctx, agentID, node, ttl, now)
		return err
	})
	return claim, won, err
}

func (s *CoordinationStore) claimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Claim{}, false, mapErr(ctx, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	c, err := scanClaim(tx.QueryRow(ctx, `SELECT `+claimCols+` FROM claim_agent($1, $2, $3, $4) c`,
		agentID, node, interval(ttl), now))
	if err != nil {
		return domain.Claim{}, false, mapErr(ctx, err)
	}
	if !c.claimed {
		return domain.Claim{}, false, mapErr(ctx, tx.Commit(ctx))
	}
	c.dueAt = now
	claim, err := fillClaim(ctx, tx, c)
	if err != nil {
		return domain.Claim{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Claim{}, false, mapErr(ctx, err)
	}
	return claim, true, nil
}

func (s *CoordinationStore) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) (claims []domain.Claim, err error) {
	err = s.retry(ctx, "claim due", func() error {
		var err error
		claims, err = s.claimDue(ctx, node, ttl, limit, now)
		return err
	})
	return claims, err
}

func (s *CoordinationStore) claimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	rows, err := tx.Query(ctx, `SELECT `+claimCols+` FROM claim_due_agents($1, $2, $3, $4) c`,
		node, interval(ttl), limit, now)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	won, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (claimRow, error) { return scanClaim(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	var out []domain.Claim
	for _, c := range won {
		c.dueAt = now
		claim, err := fillClaim(ctx, tx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, claim)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

func (s *CoordinationStore) RenewLeases(ctx context.Context, node string, agentIDs []string, ttl time.Duration, now time.Time) ([]string, error) {
	var renewed []string
	err := s.retry(ctx, "renew leases", func() error {
		// a procedure that commits after each row (K-88): CALLed on the pool,
		// never inside a transaction block, a batch or a pipeline
		return mapErr(ctx, s.pool.QueryRow(ctx, `CALL renew_leases($1, $2, $3, $4, $5)`, node, agentIDs, interval(ttl), now, []string{}).Scan(&renewed))
	})
	if err != nil {
		return nil, err
	}
	if len(renewed) == 0 {
		return nil, nil
	}
	return renewed, nil
}

func (s *CoordinationStore) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	return s.retry(ctx, "release lease", func() error {
		_, err := s.pool.Exec(ctx, `SELECT release_lease($1, $2)`, agentID, epoch)
		return mapErr(ctx, err)
	})
}

// ---- commit ---------------------------------------------------------------

func (s *CoordinationStore) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if err := domain.CommitPlaced(c); err != nil {
		return err
	}
	query, args, err := commitCall(c, now)
	if err != nil {
		return err
	}
	return s.retry(ctx, "commit", func() error {
		_, err := s.pool.Exec(ctx, query, args...)
		return mapErr(ctx, err)
	})
}

// commitCall is the commit_step call that commits c, and its arguments: a
// commit no store could apply is refused here, before anything is sent.
func commitCall(c domain.StepCommit, now time.Time) (string, []any, error) {
	if err := domain.CheckCommitShape(c); err != nil {
		return "", nil, err
	}
	all := c.Sends()
	sends := make([]sendJSON, 0, len(all))
	var spawned []domain.Binding
	for i, x := range all {
		j := sendJSON{To: string(x.To), Type: x.Type, Body: rawOrNull(x.Body), Trace: x.Trace, For: string(x.For), Grant: x.Grant, Speaker: x.Speaker}
		if x.To.IsActor() {
			// the message's id, body and due time, as every store makes them
			m := domain.SendMessage(domain.Agent{ID: c.AgentID}, c.Epoch, c.Step, i, x, now)
			j.ID, j.Body, j.At = m.ID, rawOrNull(m.Payload), tsp(m.DeliverAt)
			// whether it comes back to the sender should its addressee be
			// closed at the commit (domain.Bounces)
			j.Bounce = x.Spawn == nil && domain.Bounces(m)
		}
		if len(j.Body) == 0 && !x.To.IsOutside() {
			j.Body = json.RawMessage("null")
		}
		if x.Spawn != nil {
			j.Spawn = &spawnJSON{Agent: toAgentJSON(x.Spawn.Agent)}
			// the spawn's binding to the parent, then the child's own
			spawned = append(spawned, domain.SpawnBinding(domain.Agent{ID: string(x.To)}, domain.Agent{ID: c.AgentID}, x.Spawn))
			for _, b := range x.Spawn.Bindings {
				b.Target = domain.BindingTarget{Actor: string(x.To)}
				spawned = append(spawned, b)
			}
		}
		if j.Grant == nil {
			j.Grant = []domain.Address{}
		}
		sends = append(sends, j)
	}
	spawnBinds, err := toBindingsJSON(spawned)
	if err != nil {
		return "", nil, err
	}
	subscribe, err := toBindingsJSON(c.Out.Subscribe)
	if err != nil {
		return "", nil, err
	}
	var status *string
	if c.Out.Status != "" {
		st := string(c.Out.Status)
		status = &st
	}
	// no labels is NULL: the procedure writes the session's labels only for
	// a commit that carries one (K-60 item 6)
	var labels any
	if len(c.Out.Labels) > 0 {
		labels = mustJSON(c.Out.Labels)
	}
	meter := c.Out.Meter.Clone()
	if meter == nil {
		meter = domain.Meter{}
	}
	withdraw := domain.WithdrawIDs(c.Out.Withdraw)
	if withdraw == nil {
		withdraw = []string{}
	}
	return `SELECT commit_step($1, $2, $3, $4, $5::text, $6::jsonb, $7::bigint[], $8::text[], $9::text, $10, $11::jsonb,
		                    $12::jsonb, $13::jsonb, $14::jsonb, $15::jsonb, $16::jsonb, $17, $18, $19)`,
		[]any{c.AgentID, c.Epoch, c.Step, c.Node,
			jsonArg(c.Out.Recorded), notesJSON(c.Out.Notes), c.Out.Consumed, withdraw,
			jsonArg(c.Out.State), status, jsonArg(c.Out.Projection),
			mustJSON(sends), labels, mustJSON(meter),
			mustJSON(spawnBinds), mustJSON(subscribe),
			c.Out.Done, domain.MaxTreeDepth, now}, nil
}

// sendJSON is one send as commit_step reads it (domain.Send); an actor
// send's id, body and due time are filled as every store fills them.
type sendJSON struct {
	To   string `json:"to"`
	Type string `json:"type"`
	// Body is absent, not null, for an outbox row with no body: commit_step
	// stores no blob for it, as memory and SQLite store none for a send with
	// no bytes; every other send keeps a JSON null (commitCall)
	Body  json.RawMessage  `json:"body,omitempty"`
	At    *time.Time       `json:"at,omitempty"`
	ID    string           `json:"id,omitempty"`
	Trace string           `json:"trace"`
	For   string           `json:"for,omitempty"`
	Grant []domain.Address `json:"grant"`
	Spawn *spawnJSON       `json:"spawn,omitempty"`
	// Bounce says the message comes back to its sender as an undeliverable
	// one if its addressee is closed at the commit (domain.Bounces)
	Bounce bool `json:"bounce,omitempty"`
	// Speaker is the send's (domain.Send.Speaker), written on the message
	// or the outbox row it makes
	Speaker *domain.Speaker `json:"speaker,omitempty"`
}

// ForkSession implements domain.CoordinationStore through fork_session.
func (s *CoordinationStore) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	if err := domain.RenamesPlaced(cmd.NewID, cmd.AgentIDs, cmd.BindingIDs); err != nil {
		return domain.Session{}, err
	}
	if err := cmd.Validate(); err != nil {
		return domain.Session{}, err
	}
	if err := domain.PlacedWith(cmd.NewID, cmd.From, "new_id"); err != nil {
		return domain.Session{}, err
	}
	states := map[string]*string{}
	for k, v := range cmd.States {
		states[k] = opaqueArg(v)
	}
	agents, binds := cmd.AgentIDs, cmd.BindingIDs
	if agents == nil {
		agents = map[string]string{}
	}
	if binds == nil {
		binds = map[string]string{}
	}
	// the definition the fork runs instead of its origin's, when it names one
	var def any
	if d := cmd.Definition; d != nil {
		def = mustJSON(map[string]any{"release": d.Release, "revision": d.Revision, "build": d.Build, "manifest": rawOrNull(d.Manifest)})
	}
	var asOf *time.Time // the position's time, when the fork names one (domain.ForkOrigin.AsOf)
	if !cmd.AsOf.IsZero() {
		at := cmd.AsOf.UTC()
		asOf = &at
	}
	ses, err := scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM fork_session($1, $2, $3, $4::jsonb, $5::jsonb, $6::jsonb, $7::jsonb, $8, $9, $10::jsonb, $11::text, $12, $13::jsonb, $14::jsonb)`,
		cmd.From, cmd.At, cmd.NewID, mustJSON(agents), mustJSON(binds), mustJSON(states), jsonArg(cmd.Params), cmd.By, now, def, string(cmd.Kind.OrLive()), asOf, mustJSON(orNoCaps(cmd.Caps)), stateHashesArg(cmd.StateHashes)))
	if err != nil {
		if near, ok := forkPoints(err); ok {
			return domain.Session{}, domain.ErrForkPosition(cmd.From, cmd.At, near.Before, near.After)
		}
		return domain.Session{}, mapErr(ctx, err)
	}
	return ses, nil
}

// forkPoints reads the nearest write ends out of fork_session's refusal of
// a position that ends no write (its DETAIL).
func forkPoints(err error) (near struct{ Before, After int64 }, ok bool) {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || !strings.HasPrefix(pgErr.Message, domain.CodeInvalidParams+": position") || pgErr.Detail == "" {
		return near, false
	}
	return near, json.Unmarshal([]byte(pgErr.Detail), &near) == nil
}

// JoinParticipant implements domain.CoordinationStore through join_participant.
func (s *CoordinationStore) JoinParticipant(ctx context.Context, sessionID string, p domain.Participant, max int) (domain.Participant, error) {
	p.ID, p.LeftAt, p.Scopes = "", nil, domain.NormalizeScopes(p.Scopes)
	p.JoinedAt = usec(p.JoinedAt)
	return s.participantCall(ctx, "join participant", `SELECT join_participant($1, $2::jsonb, $3)`, sessionID, mustJSON(p), max)
}

// LeaveParticipant implements domain.CoordinationStore through leave_participant.
func (s *CoordinationStore) LeaveParticipant(ctx context.Context, sessionID, participantID string, now time.Time) (domain.Participant, error) {
	return s.participantCall(ctx, "leave participant", `SELECT leave_participant($1, $2, $3)`, sessionID, participantID, now)
}

// IdentifyParticipant implements domain.CoordinationStore through
// identify_participant; the scopes go normalized (domain.NormalizeScopes),
// so the procedure compares them as JSON.
func (s *CoordinationStore) IdentifyParticipant(ctx context.Context, sessionID, participantID, subject string, audience domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	norm := domain.NormalizeScopes(scopes)
	if norm == nil {
		norm = []string{}
	}
	return s.participantCall(ctx, "identify participant", `SELECT identify_participant($1, $2, $3, $4, $5::jsonb, $6)`, sessionID, participantID, subject, string(audience), mustJSON(norm), now)
}

// participantCall runs one participant proc and decodes the participant it
// returns.
func (s *CoordinationStore) participantCall(ctx context.Context, op, sql string, args ...any) (domain.Participant, error) {
	var out domain.Participant
	err := s.retry(ctx, op, func() error {
		var raw []byte
		if err := s.pool.QueryRow(ctx, sql, args...).Scan(&raw); err != nil {
			return mapErr(ctx, err)
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return domain.Internal("decode participant", err)
		}
		return nil
	})
	return out, err
}

// AdvanceClock implements domain.Sessions through advance_clock.
func (s *CoordinationStore) AdvanceClock(ctx context.Context, sessionID string, by time.Duration, now time.Time) (domain.ClockAdvance, error) {
	if err := domain.ValidClockAdvance(by); err != nil {
		return domain.ClockAdvance{}, err
	}
	var out domain.ClockAdvance
	err := s.retry(ctx, "advance clock", func() error {
		var offsetMS int64
		var due int
		if err := s.pool.QueryRow(ctx, `SELECT offset_ms, due FROM advance_clock($1, $2, $3)`, sessionID, by.Milliseconds(), now).Scan(&offsetMS, &due); err != nil {
			return mapErr(ctx, err)
		}
		out = domain.ClockAdvance{Offset: time.Duration(offsetMS) * time.Millisecond, Due: due}
		return nil
	})
	return out, err
}

// MarkPartitionErasing implements domain.Sessions through
// mark_partition_erasing; a zero until is sent as NULL, which clears.
func (s *CoordinationStore) MarkPartitionErasing(ctx context.Context, app, partition string, until time.Time) error {
	if err := domain.ValidPartitionMark(app, partition); err != nil {
		return err
	}
	var arg any
	if !until.IsZero() {
		arg = until.Truncate(time.Microsecond)
	}
	return s.retry(ctx, "mark partition erasing", func() error {
		_, err := s.pool.Exec(ctx, `SELECT mark_partition_erasing($1, $2, $3)`, app, partition, arg)
		return mapErr(ctx, err)
	})
}

// AppendEvents implements domain.CoordinationStore through append_events.
func (s *CoordinationStore) AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error {
	rows := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		rows = append(rows, map[string]any{"agent_id": ev.AgentID, "kind": ev.Kind, "payload": rawOrNull(ev.Payload)})
	}
	return s.retry(ctx, "append events", func() error {
		_, err := s.pool.Exec(ctx, `SELECT append_events($1, $2::jsonb, $3)`, sessionID, mustJSON(rows), now)
		return mapErr(ctx, err)
	})
}

func (s *CoordinationStore) LoadSteps(ctx context.Context, agentID string, epoch int64) ([]domain.TurnStep, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("t.", stepCols)+` FROM load_steps($1, $2) t`, agentID, epoch)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.TurnStep, error) { return scanStep(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// ---- teardown -------------------------------------------------------------

func (s *CoordinationStore) TerminateSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	return s.count(ctx, `SELECT terminate_subtree($1, $2)`, rootID, now)
}

func (s *CoordinationStore) TerminateSession(ctx context.Context, sessionID string, now time.Time) (int, error) {
	return s.count(ctx, `SELECT terminate_session($1, $2)`, sessionID, now)
}

// DeleteSession implements domain.Sessions through delete_session, one
// set-based transaction.
// ArchiveSession implements domain.Sessions through archive_session.
func (s *CoordinationStore) ArchiveSession(ctx context.Context, sessionID string, rec domain.SessionArchive) error {
	rec = archiveRecord(rec)
	return s.retry(ctx, "archive session", func() error {
		_, err := s.pool.Exec(ctx, `SELECT archive_session($1, $2::jsonb, $3, $4)`, sessionID, mustJSON(rec), rec.Head, rec.At)
		return mapErr(ctx, err)
	})
}

func (s *CoordinationStore) DeleteSession(ctx context.Context, sessionID string) (bool, error) {
	var deleted bool
	err := s.retry(ctx, "delete session", func() error {
		return mapErr(ctx, s.pool.QueryRow(ctx, `SELECT delete_session($1)`, sessionID).Scan(&deleted))
	})
	return deleted, err
}

func (s *CoordinationStore) KillSubtree(ctx context.Context, rootID string, now time.Time) (int, error) {
	return s.count(ctx, `SELECT kill_subtree($1, $2)`, rootID, now)
}

func (s *CoordinationStore) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	n, err := s.count(ctx, `SELECT sweep($1)`, now)
	if err != nil {
		return domain.SweepResult{}, err
	}
	return domain.SweepResult{Terminated: n}, nil
}

func (s *CoordinationStore) count(ctx context.Context, sql string, args ...any) (int, error) {
	var n int
	if err := s.retry(ctx, "teardown", func() error { return mapErr(ctx, s.pool.QueryRow(ctx, sql, args...).Scan(&n)) }); err != nil {
		return 0, err
	}
	return n, nil
}

// ---- outbox ---------------------------------------------------------------

func (s *CoordinationStore) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	// A mailbox that never drops (K-57): the listener only puts, which never
	// blocks, so the connection is read as fast as the server sends and
	// nothing is lost to a full buffer. The pump is this watch's one
	// goroutine beside the listener's; it ends with ctx or with the listener
	// (the connection lost: done closes the mailbox), and the channel closes
	// with it, as the watch's always did.
	mb := domain.NewNoticeMailbox()
	err := s.listen(ctx, "agent_work", func(payload string) {
		var p struct {
			AgentID   string `json:"agent_id"`
			SessionID string `json:"session_id"`
			NodeHint  string `json:"node_hint"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil {
			return
		}
		mb.Put(domain.WorkNotice{AgentID: p.AgentID, SessionID: p.SessionID, NodeHint: p.NodeHint})
	}, mb.Close)
	if err != nil {
		return nil, err
	}
	go mb.Pump(ctx)
	if s.watchHook != nil {
		s.watchHook(mb)
	}
	return mb.Chan(), nil
}

// WatchEvict is WatchWork for the agent_evict channel.
func (s *CoordinationStore) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	ch := make(chan domain.EvictNotice, watchBuffer)
	err := s.listen(ctx, "agent_evict", func(payload string) {
		var p struct {
			AgentID  string `json:"agent_id"`
			NewEpoch int64  `json:"new_epoch"`
		}
		if json.Unmarshal([]byte(payload), &p) != nil {
			return
		}
		select {
		case ch <- domain.EvictNotice{AgentID: p.AgentID, NewEpoch: p.NewEpoch}:
		default:
		}
	}, func() { close(ch) })
	if err != nil {
		return nil, err
	}
	return ch, nil
}

// listen opens its own connection (LISTEN binds to a session, so a pooled
// connection cannot be shared), subscribes before returning so no notice
// after the call is missed, and forwards payloads until ctx is done, the connection is lost, or its ping (domain.ListenerPing) fails.
//
// The listener's connection is its own, not the pool's, so a closed pool
// would not stop it: the pool is pinged first, and a watch on a store that
// cannot be reached is refused as unavailable, as every other call is
// (coordtest RunDown).
func (s *CoordinationStore) listen(ctx context.Context, channel string, deliver func(string), done func()) error {
	if err := s.pool.Ping(ctx); err != nil {
		return mapErr(ctx, err)
	}
	conn, err := pgx.ConnectConfig(ctx, s.pool.Config().ConnConfig)
	if err != nil {
		return mapErr(ctx, err)
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		_ = conn.Close(ctx)
		return mapErr(ctx, err)
	}
	go func() {
		defer done()
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = conn.Close(closeCtx)
		}()
		s.ping.Listen(ctx, func(wctx context.Context) (string, bool, error) {
			n, err := conn.WaitForNotification(wctx)
			if n != nil {
				return n.Payload, true, err
			}
			return "", false, err
		}, conn.Ping, deliver)
	}()
	return nil
}

// ---- marshaling -----------------------------------------------------------

// The *JSON types describe rows for the stored procedures with the target
// table's column names so jsonb_populate_record maps them. A zero time is
// sent as null; the procedures apply the same defaults the in-memory store
// does.

type sessionJSON struct {
	ID            string               `json:"id"`
	ExternalID    string               `json:"external_id,omitempty"`
	EntryAgent    string               `json:"entry_agent,omitempty"`
	App           string               `json:"app"`
	Release       string               `json:"release_version"`
	Build         string               `json:"build"`
	Manifest      json.RawMessage      `json:"manifest"`
	Revision      int                  `json:"revision"`
	Status        string               `json:"status"`
	Grants        []domain.Grant       `json:"grants"`
	Labels        map[string]string    `json:"labels"`
	Params        json.RawMessage      `json:"params"`
	CreatedAt     *time.Time           `json:"created_at"`
	ClosedAt      *time.Time           `json:"closed_at"`
	Caps          []domain.Cap         `json:"caps"`
	Participants  []domain.Participant `json:"participants"`
	Partition     string               `json:"partition"`
	PartitionMode string               `json:"partition_mode"`
	Predecessor   string               `json:"predecessor"`
	Kind          string               `json:"kind"`
}

func toSessionJSON(s domain.Session) sessionJSON {
	return sessionJSON{
		ID: s.ID, ExternalID: s.ExternalID, EntryAgent: s.EntryAgent, App: s.App, Release: s.Release, Build: s.Build, Manifest: rawOrNull(s.Manifest), Revision: s.Revision, Status: string(s.Status),
		Grants: s.Grants, Labels: s.Labels, Params: rawOrNull(s.Params),
		CreatedAt: tsp(s.CreatedAt), ClosedAt: tsq(s.ClosedAt), Caps: orNoCaps(s.Caps), Participants: usecs(s.Participants), Partition: s.Partition, PartitionMode: string(s.PartitionMode),
		Predecessor: s.Predecessor, Kind: string(s.Kind.OrLive()),
	}
}

type agentJSON struct {
	ID             string                     `json:"id"`
	SessionID      string                     `json:"session_id"`
	ParentID       string                     `json:"parent_id"`
	DefinitionURN  string                     `json:"definition_urn"`
	Modules        map[string]json.RawMessage `json:"modules"`
	Status         string                     `json:"status"`
	State          *string                    `json:"state"` // the bytes as a JSON string: jsonb would rewrite them (opaqueArg)
	Epoch          int64                      `json:"epoch"`
	LeaseHolder    string                     `json:"lease_holder"`
	LeaseExpiresAt *time.Time                 `json:"lease_expires_at"`
	LastTurnAt     *time.Time                 `json:"last_turn_at"`
	TurnCount      int                        `json:"turn_count"`
	FailedTurns    int                        `json:"failed_turns"`
	MaxLifetimeAt  *time.Time                 `json:"max_lifetime_at"`
	CreatedAt      *time.Time                 `json:"created_at"`
	ClosedAt       *time.Time                 `json:"closed_at"`
	IdleSecs       int64                      `json:"idle_secs"`
	Granted        []domain.Address           `json:"granted"`
	Caps           []domain.Cap               `json:"caps"`
	Name           string                     `json:"name"`
	StateRelease   string                     `json:"state_release"`
	InstanceKey    string                     `json:"instance_key"`
	Projection     json.RawMessage            `json:"projection"`
	PrincipalKind  string                     `json:"principal_kind"`
	PrincipalOf    string                     `json:"principal_participant"`
}

func toAgentJSON(a domain.Agent) agentJSON {
	return agentJSON{
		ID: a.ID, SessionID: a.SessionID, ParentID: a.ParentID, DefinitionURN: a.DefinitionURN,
		Modules: a.Modules, Status: string(a.Status), State: opaqueArg(a.State),
		Epoch: a.Epoch, LeaseHolder: a.LeaseHolder, LeaseExpiresAt: tsq(a.LeaseExpiresAt), LastTurnAt: tsq(a.LastTurnAt),
		TurnCount: a.TurnCount, FailedTurns: a.FailedTurns, MaxLifetimeAt: tsp(a.MaxLifetimeAt),
		CreatedAt: tsp(a.CreatedAt), ClosedAt: tsq(a.ClosedAt), IdleSecs: int64(a.Idle.D() / time.Second), Granted: orNoAddresses(a.Granted), Caps: orNoCaps(a.Caps),
		Name: a.Name, StateRelease: a.StateRelease, InstanceKey: a.InstanceKey, Projection: rawOrNull(a.Projection),
		PrincipalKind: string(a.Principal.Kind), PrincipalOf: a.Principal.Participant,
	}
}

type messageJSON struct {
	MessageID    string          `json:"message_id"`
	SessionID    string          `json:"session_id"`
	ToAgent      string          `json:"to_agent"`
	FromAgent    string          `json:"from_agent"`
	Kind         string          `json:"kind"`
	Payload      json.RawMessage `json:"payload"`
	DeliverAt    *time.Time      `json:"deliver_at"`
	TraceContext string          `json:"trace_context"`
	CreatedAt    *time.Time      `json:"created_at"`
	Speaker      *domain.Speaker `json:"speaker"`
	// IfLedgerHead is insert_message's precondition (Message.IfLedgerHead):
	// read from the document by the procedure, not a column of message
	// (jsonb_populate_record ignores it), so it is never stored.
	IfLedgerHead *int64 `json:"if_ledger_head,omitempty"`
}

func toMessageJSON(m domain.Message) messageJSON {
	return messageJSON{
		MessageID: m.ID, SessionID: m.SessionID, ToAgent: m.ToAgent, FromAgent: m.FromAgent,
		Kind: string(m.Kind), Payload: rawOrNull(m.Payload), DeliverAt: tsp(m.DeliverAt),
		TraceContext: m.TraceContext, CreatedAt: tsp(m.CreatedAt), Speaker: m.Speaker, IfLedgerHead: m.IfLedgerHead,
	}
}

// speakerOf is a stored speaker (jsonb): nil for NULL.
func speakerOf(raw []byte) (*domain.Speaker, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var sp domain.Speaker
	if err := json.Unmarshal(raw, &sp); err != nil {
		return nil, fmt.Errorf("decode speaker: %w", err)
	}
	return &sp, nil
}

type spawnJSON struct {
	Agent agentJSON `json:"agent"`
}

// bindingJSON is a binding as the procedures read it (_insert_binding):
// its row, plus start_now, which seeds its start from the ledger.
type bindingJSON struct {
	ID               string   `json:"id"`
	SourceKind       string   `json:"source_kind"`
	SourceActor      string   `json:"source_actor"`
	SourceDefinition string   `json:"source_definition"`
	Descendants      bool     `json:"descendants"`
	SourceRoles      []string `json:"source_roles"`
	Types            []string `json:"types"`
	TargetActor      string   `json:"target_actor"`
	TargetStream     string   `json:"target_stream"`
	Made             string   `json:"made"`
	Position         int64    `json:"position"`
	StartNow         bool     `json:"start_now"`
}

// toBindingsJSON validates each binding's shape (domain.Binding.Validate,
// req.invalid) and encodes it.
func toBindingsJSON(bs []domain.Binding) ([]bindingJSON, error) {
	out := make([]bindingJSON, 0, len(bs))
	for _, b := range bs {
		if err := b.Validate(); err != nil {
			return nil, err
		}
		out = append(out, bindingJSON{ID: b.ID, SourceKind: string(b.Source.Kind), SourceActor: b.Source.Actor,
			SourceDefinition: b.Source.Definition, Descendants: b.Source.Descendants,
			SourceRoles: append([]string{}, b.Source.Roles...),
			Types:       append([]string{}, b.Types...),
			TargetActor: b.Target.Actor, TargetStream: b.Target.Stream, Made: string(b.Made), Position: b.Position, StartNow: b.StartNow})
	}
	return out, nil
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("postgres: marshal %T: %v", v, err)) // only reachable with invalid RawMessage input
	}
	return string(b)
}

// jsonArg passes a RawMessage as a jsonb parameter, NULL when empty.
func jsonArg(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// opaqueArg carries the behavior's bytes (an actor's state, a step's
// entries) inside a JSON document as a JSON string, nil when empty: the
// procedure reads it with ->> (or into a text column), so the bytes arrive
// as given; a JSON value there would be rewritten by jsonb (model.md §2.4).
func opaqueArg(raw json.RawMessage) *string {
	if len(raw) == 0 {
		return nil
	}
	s := string(raw)
	return &s
}

// rawOrNull keeps an empty RawMessage from marshaling as invalid JSON.
func rawOrNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func rawOf(b []byte) json.RawMessage {
	if b == nil {
		return nil
	}
	return json.RawMessage(b)
}

// archiveRecord is rec as archive_session takes it: its instant in UTC at
// the microsecond, since it goes both inside the record's JSON and as the
// call's parameter (usec).
func archiveRecord(rec domain.SessionArchive) domain.SessionArchive {
	rec.At = usec(rec.At.UTC())
	return rec
}

// usec is t at the resolution Postgres keeps a time at, the microsecond,
// cut down. An instant reaches the procedures by two roads: a call's
// parameter, which pgx cuts down to the microsecond, and a column of a JSON
// row, which Postgres reads from its text and ROUNDS to the microsecond. Left
// alone, the same instant met itself one microsecond later on the second
// road, and a message due at the call's now was not due at it (no work
// notice, no claim: docs/read-write.md, "An instant at the microsecond").
// Every time that goes into JSON passes through here (tsp, tsq, usecs;
// TestEveryTimeInTheJSONIsAtTheMicrosecond fills each field of the *JSON
// types, the archive's record and the import's rows and fails on one that
// does not).
func usec(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

// tsp is t for a JSON row: nil when zero, else at the microsecond.
func tsp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := usec(t)
	return &u
}

// usecs is ps with their times at the microsecond (a copy: the caller's
// slice is not touched).
func usecs(ps []domain.Participant) []domain.Participant {
	if ps == nil {
		return nil
	}
	out := make([]domain.Participant, len(ps))
	for i, p := range ps {
		p.JoinedAt, p.LeftAt = usec(p.JoinedAt), tsq(p.LeftAt)
		out[i] = p
	}
	return out
}

// tsq is *t for a JSON row, at the microsecond.
func tsq(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := usec(*t)
	return &u
}

// utcp is *t in UTC at the microsecond.
func utcp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := usec(t.UTC())
	return &u
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func interval(d time.Duration) pgtype.Interval {
	return pgtype.Interval{Microseconds: d.Microseconds(), Valid: true}
}

// ---- scanning -------------------------------------------------------------

type scanner interface {
	Scan(dest ...any) error
}

func scanSession(r scanner) (domain.Session, error) {
	var s domain.Session
	var status string
	var grants, labels, params, forked, participants, meter, caps, manifest, archive, outcome []byte
	var closed *time.Time
	var mode, kind string
	var offsetMS int64
	if err := r.Scan(&s.ID, &s.App, &s.Release, &status, &grants, &labels, &params, &s.CreatedAt, &closed, &meter, &s.ExternalID, &s.EntryAgent, &caps, &forked, &participants, &s.Revision, &s.Partition, &mode, &s.Build, &manifest, &archive, &s.Successor, &s.Predecessor, &kind, &s.Placement, &offsetMS, &outcome, &s.OriginApp, &s.OriginPartition); err != nil {
		return domain.Session{}, err
	}
	if len(outcome) > 0 && string(outcome) != "null" {
		var o domain.Outcome
		if err := json.Unmarshal(outcome, &o); err != nil {
			return domain.Session{}, fmt.Errorf("decode outcome: %w", err)
		}
		s.Outcome = &o
	}
	s.ClockOffset = time.Duration(offsetMS) * time.Millisecond
	s.PartitionMode = domain.PartitionMode(mode)
	s.Kind = domain.SessionKind(kind)
	if len(archive) > 0 && string(archive) != "null" {
		var a domain.SessionArchive
		if err := json.Unmarshal(archive, &a); err != nil {
			return domain.Session{}, fmt.Errorf("decode archive: %w", err)
		}
		a.At = a.At.UTC()
		s.Archive = &a
	}
	var err error
	if s.Meter, err = decodeMeter(meter); err != nil {
		return domain.Session{}, err
	}
	if s.Caps, err = decodeCaps(caps); err != nil {
		return domain.Session{}, err
	}
	if len(participants) > 0 && string(participants) != "[]" && string(participants) != "null" {
		if err := json.Unmarshal(participants, &s.Participants); err != nil {
			return domain.Session{}, fmt.Errorf("decode participants: %w", err)
		}
	}
	if len(forked) > 0 && string(forked) != "null" {
		var o domain.ForkOrigin
		if err := json.Unmarshal(forked, &o); err != nil {
			return domain.Session{}, fmt.Errorf("decode forked_from: %w", err)
		}
		if !o.AsOf.IsZero() {
			o.AsOf = o.AsOf.UTC()
		}
		s.ForkedFrom = &o
	}
	s.Status = domain.SessionStatus(status)
	if len(grants) > 0 {
		if err := json.Unmarshal(grants, &s.Grants); err != nil {
			return domain.Session{}, fmt.Errorf("decode grants: %w", err)
		}
	}
	if len(labels) > 0 {
		if err := json.Unmarshal(labels, &s.Labels); err != nil {
			return domain.Session{}, fmt.Errorf("decode labels: %w", err)
		}
	}
	s.Params = rawOf(params)
	s.Manifest = rawOf(manifest)
	s.CreatedAt = s.CreatedAt.UTC()
	s.ClosedAt = utcp(closed)
	return s, nil
}

func scanAgent(r scanner) (domain.Agent, error) {
	var a domain.Agent
	err := scanAgentInto(r, &a)
	return a, err
}

// scanAgentInto scans lead columns (if any) then the agent columns.
func scanAgentInto(r scanner, a *domain.Agent, lead ...any) error {
	var parent, holder *string
	var status string
	var modules, state, projection, initialProjection []byte
	var leaseExp, lastTurn, closed *time.Time
	var idleSecs int64
	var granted, meter, caps, subtree []byte
	var principalKind string
	dest := append(lead,
		&a.ID, &a.SessionID, &parent, &a.Path, &a.DefinitionURN, &modules, &status, &state, &a.Epoch,
		&holder, &leaseExp, &lastTurn, &a.TurnCount, &a.FailedTurns, &a.MaxLifetimeAt, &a.CreatedAt, &closed, &meter, &idleSecs, &granted, &caps, &subtree,
		&a.Name, &a.StateRelease, &a.InstanceKey, &a.LedgerHead, &projection, &a.ClosedPos, &a.FinalEpoch, &principalKind, &a.Principal.Participant,
		&a.SpawnedSessionStep, &a.LastSessionStep, &initialProjection)
	if err := r.Scan(dest...); err != nil {
		return err
	}
	a.Principal.Kind = domain.ActorPrincipalKind(principalKind)
	var err error
	if a.Meter, err = decodeMeter(meter); err != nil {
		return err
	}
	if a.Subtree, err = decodeMeter(subtree); err != nil {
		return err
	}
	if a.Caps, err = decodeCaps(caps); err != nil {
		return err
	}
	a.Idle = domain.Duration(time.Duration(idleSecs) * time.Second)
	a.ParentID = deref(parent)
	a.Status = domain.AgentStatus(status)
	if len(modules) > 0 {
		if err := json.Unmarshal(modules, &a.Modules); err != nil {
			return fmt.Errorf("decode modules: %w", err)
		}
	}
	if len(granted) > 0 {
		if err := json.Unmarshal(granted, &a.Granted); err != nil {
			return fmt.Errorf("decode granted: %w", err)
		}
		if len(a.Granted) == 0 {
			a.Granted = nil
		}
	}
	a.State = rawOf(state)
	a.Projection = rawOf(projection)
	a.InitialProjection = rawOf(initialProjection)
	a.LeaseHolder = deref(holder)
	a.LeaseExpiresAt = utcp(leaseExp)
	a.LastTurnAt = utcp(lastTurn)
	a.MaxLifetimeAt = a.MaxLifetimeAt.UTC()
	a.CreatedAt = a.CreatedAt.UTC()
	a.ClosedAt = utcp(closed)
	return nil
}

func scanMessage(r scanner) (domain.Message, error) {
	var m domain.Message
	var from *string
	var kind string
	var payload []byte
	var processed *time.Time
	var via, speaker []byte
	if err := r.Scan(&m.Seq, &m.ID, &m.SessionID, &m.ToAgent, &from, &kind, &payload, &m.DeliverAt,
		&m.TraceContext, &m.CreatedAt, &processed, &m.ProcessedEpoch, &m.ProcessedPos, &via, &speaker, &m.Withdrawn); err != nil {
		return domain.Message{}, err
	}
	var err error
	if m.Speaker, err = speakerOf(speaker); err != nil {
		return domain.Message{}, err
	}
	if len(via) > 0 {
		m.Via = &domain.Delivery{}
		if err := json.Unmarshal(via, m.Via); err != nil {
			return domain.Message{}, fmt.Errorf("decode delivery: %w", err)
		}
	}
	m.FromAgent = deref(from)
	m.Kind = domain.MessageKind(kind)
	m.Payload = rawOf(payload)
	m.DeliverAt = m.DeliverAt.UTC()
	m.CreatedAt = m.CreatedAt.UTC()
	m.ProcessedAt = utcp(processed)
	return m, nil
}

func scanStep(r scanner) (domain.TurnStep, error) { return scanStepWith(r) }

// scanStepWith scans the step columns, then trailing columns into extra.
func scanStepWith(r scanner, extra ...any) (domain.TurnStep, error) {
	var st domain.TurnStep
	var entries, meter, notes, projection []byte
	dest := append([]any{&st.AgentID, &st.Epoch, &st.Step, &entries, &st.Processed, &st.Final, &st.CommittedAt, &meter, &st.Pos, &notes, &st.SessionStep, &projection}, extra...)
	if err := r.Scan(dest...); err != nil {
		return domain.TurnStep{}, err
	}
	st.Entries = rawOf(entries)
	st.Projection = rawOf(projection)
	var err error
	if st.Meter, err = decodeMeter(meter); err != nil {
		return domain.TurnStep{}, err
	}
	if len(st.Processed) == 0 {
		st.Processed = nil
	}
	if st.Notes, err = decodeNotes(notes); err != nil {
		return domain.TurnStep{}, err
	}
	st.CommittedAt = st.CommittedAt.UTC()
	return st, nil
}

// notesJSON is a step's notes as commit_step takes them: a JSON list, '[]'
// for none.
func notesJSON(ns []domain.Note) string {
	if len(ns) == 0 {
		return "[]"
	}
	return mustJSON(ns)
}

// decodeNotes reads a notes column; none reads back as nil.
func decodeNotes(b []byte) ([]domain.Note, error) {
	if len(b) == 0 || string(b) == "[]" || string(b) == "null" {
		return nil, nil
	}
	var ns []domain.Note
	if err := json.Unmarshal(b, &ns); err != nil {
		return nil, fmt.Errorf("decode notes: %w", err)
	}
	if len(ns) == 0 {
		return nil, nil
	}
	return ns, nil
}

func scanBinding(r scanner) (domain.Binding, error) {
	var b domain.Binding
	var kind, made string
	if err := r.Scan(&b.ID, &b.Session, &kind, &b.Source.Actor, &b.Source.Definition, &b.Source.Descendants,
		&b.Source.Roles, &b.Types, &b.Target.Actor, &b.Target.Stream, &made, &b.Position, &b.Created); err != nil {
		return domain.Binding{}, err
	}
	b.Source.Kind, b.Made = domain.BindingSourceKind(kind), domain.BindingMaker(made)
	if len(b.Source.Roles) == 0 {
		b.Source.Roles = nil
	}
	if len(b.Types) == 0 {
		b.Types = nil
	}
	return b, nil
}

// ---- observation ----------------------------------------------------------

func (s *CoordinationStore) LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	// One snapshot for both statements: a commit is in a read whole or not
	// at all. Read committed would give each statement its own, and a commit
	// landing between them would return its step without the rows it wrote.
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	return s.ledgerSince(ctx, tx, sessionID, afterPos, limit)
}

// stepRowsQuery is ledgerSince's statement of a session's steps past a
// position ($2), at most $3 (0: every one): the ledger read's step rows,
// whose steps are a ledger page's (domain.SnapshotQuery.StepsOfRows). It
// is the procedure ledger_since_steps, as ledgerSince's other read is
// ledger_since_rows (002_procs.sql: K-25).
var stepRowsQuery = `SELECT * FROM ledger_since_steps($1, $2, $3)`

// ledgerSince is LedgerSince's read in tx, a repeatable-read transaction:
// its two procedures' reads see one snapshot (a STABLE function reads the
// snapshot of the statement that calls it, and a repeatable-read
// transaction's statements share one). A limit of 0 (or less) reads every
// row (LIMIT NULL).
func (s *CoordinationStore) ledgerSince(ctx context.Context, tx querier, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM ledger_since_rows($1, $2, $3)`, sessionID, afterPos, limit)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.LedgerEntry, error) {
		var e domain.LedgerEntry
		var payload, speaker []byte
		var deliverAt, createdAt *time.Time
		if err := r.Scan(&e.Pos, &e.Entry, &e.Kind, &e.FromAgent, &e.ToAgent, &e.Seq, &payload, &e.At, &e.Epoch, &e.TraceContext, &e.OriginPos, &e.ForkPoint, &speaker, &deliverAt, &createdAt, &e.For, &e.Uncarried); err != nil {
			return e, err
		}
		if deliverAt != nil && createdAt != nil {
			e.DeliverAt = domain.DueLater(*deliverAt, *createdAt)
		}
		var err error
		if e.Speaker, err = speakerOf(speaker); err != nil {
			return e, err
		}
		e.Payload = payload
		e.At = e.At.UTC()
		return e, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	if s.betweenLedgerReads != nil {
		s.betweenLedgerReads()
	}
	// Steps are a disjoint position range from the view above (turn_step.pos
	// never collides with a message/outbox/event position): read up to limit
	// of each, then merge in position order so a step interleaves with the
	// rows it caused instead of needing its own cursor.
	stepRows, err := tx.Query(ctx, stepRowsQuery, sessionID, afterPos, limit)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	steps, err := pgx.CollectRows(stepRows, func(r pgx.CollectableRow) (domain.LedgerEntry, error) {
		var origin int64
		var end bool
		st, err := scanStepWith(r, &origin, &end)
		if err != nil {
			return domain.LedgerEntry{}, err
		}
		return domain.LedgerEntry{Pos: st.Pos, Entry: domain.EntryStep, FromAgent: st.AgentID, At: st.CommittedAt, Epoch: st.Epoch, Step: &st, OriginPos: origin, ForkPoint: end}, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out = append(out, steps...)
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *CoordinationStore) LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	return ledgerEvents(ctx, s.pool, sessionID, kinds, afterPos, limit)
}

// ledgerEvents is LedgerEvents's read on q; limit 0 reads every one.
func ledgerEvents(ctx context.Context, db querier, sessionID string, kinds []string, afterPos int64, limit int) ([]domain.LedgerEntry, error) {
	q := `SELECT e.pos, e.agent_id, e.epoch, e.kind, coalesce(e.payload, '{}'::jsonb), e.created_at, coalesce(lo.origin_pos, 0),
		       we.pos IS NOT NULL
		  FROM ledger_event e
		  LEFT JOIN ledger_origin lo ON lo.pos = e.pos
		  LEFT JOIN write_end we ON we.session_id = e.session_id AND we.pos = e.pos
		 WHERE e.session_id = $1 AND e.pos > $2`
	args := []any{sessionID, afterPos}
	if len(kinds) > 0 {
		args = append(args, kinds)
		q += fmt.Sprintf(" AND e.kind = ANY($%d)", len(args))
	}
	q += " ORDER BY e.pos"
	if limit > 0 {
		args = append(args, limit)
		q += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.LedgerEntry, error) {
		var e domain.LedgerEntry
		var payload []byte
		if err := r.Scan(&e.Pos, &e.FromAgent, &e.Epoch, &e.Kind, &payload, &e.At, &e.OriginPos, &e.ForkPoint); err != nil {
			return e, err
		}
		e.Entry = domain.EntryEvent
		e.Payload = payload
		e.At = e.At.UTC()
		return e, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// sessionSteps is the snapshot's read of a session's steps on q, by
// position: those committed after since (zero: any time), at most limit
// (0: every one).
func sessionSteps(ctx context.Context, q querier, sessionID string, since time.Time, limit int) ([]domain.TurnStep, error) {
	sql, args := stepsQuery(sessionID, since, limit)
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.TurnStep, error) { return scanStep(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	if len(out) == 0 {
		return nil, nil // none, as every store answers it (and a ledger page's steps, domain.SnapshotQuery.StepsOfRows)
	}
	return out, nil
}

// stepsQuery is sessionSteps's statement and its arguments: the procedure
// session_steps (002_procs.sql: K-25), the window named only when there is
// one.
func stepsQuery(sessionID string, since time.Time, limit int) (string, []any) {
	var window *time.Time
	if !since.IsZero() {
		window = &since
	}
	return `SELECT ` + prefixed("t.", stepCols) + ` FROM session_steps($1, $2, $3) t`, []any{sessionID, window, limit}
}

// SessionSnapshot implements domain.Ledger: every part in one read-only
// repeatable-read transaction, so every statement sees the snapshot the
// first one took. A test's hook (BetweenSnapshotReads) runs between the
// ledger's statements and the rest's, and the read waits for the write it
// starts: a commit there lands, and the read must not see it.
func (s *CoordinationStore) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	ids, err := q.Sessions()
	if err != nil {
		return nil, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// one statement a kind over every id: the sessions, their agents, their
	// heads, their events, wakes and bindings; the ledger, the steps and the
	// outside rows are each session's own (a position, a limit and a window
	// are each session's)
	rows, err := tx.Query(ctx, `SELECT `+sessionCols+` FROM session WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	sessions, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Session, error) { return scanSession(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	byID := make(map[string]*domain.SessionSnapshot, len(sessions))
	for _, ses := range sessions {
		// the parts asked for are empty, not absent, when a session has none
		// (as each part's own read answers them)
		snap := &domain.SessionSnapshot{Session: ses, Agents: []domain.Agent{}}
		if len(q.EventKinds) > 0 {
			snap.Events = []domain.LedgerEntry{}
		}
		if q.Wakes {
			snap.Wakes = []domain.Message{}
		}
		if q.Bindings {
			snap.Bindings = []domain.Binding{}
		}
		byID[ses.ID] = snap
	}
	var present []string
	for _, id := range ids {
		if _, ok := byID[id]; ok {
			present = append(present, id)
		}
	}
	if len(present) == 0 {
		return nil, domain.NotFound("session", ids[0])
	}
	agentRows, err := tx.Query(ctx, `SELECT `+prefixed("a.", agentCols)+` FROM list_agents_of($1) a`, present)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	agents, err := pgx.CollectRows(agentRows, func(r pgx.CollectableRow) (domain.Agent, error) { return scanAgent(r) })
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	for _, a := range agents {
		snap := byID[a.SessionID]
		snap.Agents = append(snap.Agents, a)
	}
	headRows, err := tx.Query(ctx, `SELECT h.id, session_head(h.id) FROM unnest($1::text[]) AS h(id)`, present)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	for headRows.Next() {
		var id string
		var head int64
		if err := headRows.Scan(&id, &head); err != nil {
			headRows.Close()
			return nil, mapErr(ctx, err)
		}
		byID[id].Head = head
	}
	headRows.Close()
	if err := headRows.Err(); err != nil {
		return nil, mapErr(ctx, err)
	}
	if q.Ledger {
		for _, id := range present {
			if byID[id].Entries, err = s.ledgerSince(ctx, tx, id, q.AfterPos, max(q.Limit, 0)); err != nil {
				return nil, err
			}
		}
	}
	if s.betweenSnapshotReads != nil {
		if done := s.betweenSnapshotReads(); done != nil {
			<-done
		}
	}
	for _, id := range present {
		snap := byID[id]
		switch {
		case q.Steps && q.Ledger:
			snap.Steps = q.StepsOfRows(snap.Entries)
		case q.Steps:
			if snap.Steps, err = sessionSteps(ctx, tx, id, q.StepsCommittedSince, max(q.StepLimit, 0)); err != nil {
				return nil, err
			}
		}
		if q.Outside {
			if snap.Outside, err = outsideSince(ctx, tx, id, q.OutsideAfter, q.OutsideLimit); err != nil {
				return nil, err
			}
		}
	}
	if len(q.EventKinds) > 0 {
		evs, err := eventsOf(ctx, tx, present, q.EventKinds)
		if err != nil {
			return nil, err
		}
		for _, ev := range evs {
			snap := byID[ev.session]
			snap.Events = append(snap.Events, ev.entry)
		}
	}
	if q.Wakes {
		rows, err := tx.Query(ctx, `SELECT `+messageCols+` FROM message
			 WHERE session_id = ANY($1) AND kind = 'wake' AND processed_at IS NULL ORDER BY seq`, present)
		if err != nil {
			return nil, mapErr(ctx, err)
		}
		wakes, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Message, error) { return scanMessage(r) })
		if err != nil {
			return nil, mapErr(ctx, err)
		}
		for _, m := range wakes {
			snap := byID[m.SessionID]
			snap.Wakes = append(snap.Wakes, m)
		}
	}
	if q.Bindings {
		rows, err := tx.Query(ctx, `SELECT `+prefixed("b.", bindingCols)+` FROM list_bindings_of($1) b`, present)
		if err != nil {
			return nil, mapErr(ctx, err)
		}
		bs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Binding, error) { return scanBinding(r) })
		if err != nil {
			return nil, mapErr(ctx, err)
		}
		for _, b := range bs {
			snap := byID[b.Session]
			snap.Bindings = append(snap.Bindings, b)
		}
	}
	out := make([]domain.SessionSnapshot, 0, len(present))
	for _, id := range present {
		out = append(out, *byID[id])
	}
	return out, nil
}

// sessionEvent is a ledger event row with the session it belongs to.
type sessionEvent struct {
	session string
	entry   domain.LedgerEntry
}

// eventsOf is ledgerEvents over many sessions: the events of kinds of every
// session in ids, in position order, each with its session.
func eventsOf(ctx context.Context, db querier, ids, kinds []string) ([]sessionEvent, error) {
	rows, err := db.Query(ctx, `SELECT e.session_id, e.pos, e.agent_id, e.epoch, e.kind, coalesce(e.payload, '{}'::jsonb), e.created_at, coalesce(lo.origin_pos, 0),
		       we.pos IS NOT NULL
		  FROM ledger_event e
		  LEFT JOIN ledger_origin lo ON lo.pos = e.pos
		  LEFT JOIN write_end we ON we.session_id = e.session_id AND we.pos = e.pos
		 WHERE e.session_id = ANY($1) AND e.kind = ANY($2) ORDER BY e.pos`, ids, kinds)
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sessionEvent, error) {
		var ev sessionEvent
		var payload []byte
		e := &ev.entry
		if err := r.Scan(&ev.session, &e.Pos, &e.FromAgent, &e.Epoch, &e.Kind, &payload, &e.At, &e.OriginPos, &e.ForkPoint); err != nil {
			return ev, err
		}
		e.Entry = domain.EntryEvent
		e.Payload = payload
		e.At = e.At.UTC()
		return ev, nil
	})
	if err != nil {
		return nil, mapErr(ctx, err)
	}
	return out, nil
}

// orNoAddresses is the addresses, [] for none.
func orNoAddresses(as []domain.Address) []domain.Address {
	if as == nil {
		return []domain.Address{}
	}
	return as
}

// decodeMeter reads a meter column ({} or NULL for none).
func decodeMeter(raw []byte) (domain.Meter, error) {
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return nil, nil
	}
	var m domain.Meter
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode meter: %w", err)
	}
	return m.Clone(), nil
}

// decodeCaps reads a caps column ([] or NULL for none).
func decodeCaps(raw []byte) ([]domain.Cap, error) {
	if len(raw) == 0 || string(raw) == "[]" || string(raw) == "null" {
		return nil, nil
	}
	var c []domain.Cap
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("decode caps: %w", err)
	}
	return c, nil
}

// orNoCaps is the caps, [] for none.
func orNoCaps(c []domain.Cap) []domain.Cap {
	if c == nil {
		return []domain.Cap{}
	}
	return c
}

// StoreNow implements domain.StoreClock: the server's clock_timestamp() (the
// time of the call, not now(), which is the transaction's start).
func (s *CoordinationStore) StoreNow(ctx context.Context) (time.Time, error) {
	var at time.Time
	err := s.retry(ctx, "store now", func() error {
		if err := s.pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&at); err != nil {
			return mapErr(ctx, err)
		}
		return nil
	})
	return at.UTC(), err
}

var _ domain.StoreClock = (*CoordinationStore)(nil)

// stateHashesArg is fork_session's p_state_hashes: NULL for none.
func stateHashesArg(h map[string]string) any {
	if len(h) == 0 {
		return nil
	}
	return mustJSON(h)
}
