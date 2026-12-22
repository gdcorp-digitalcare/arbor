//go:build integration

package postgres_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/postgres"
)

// The probes of the young-plan survey (youngplan_survey_test.go): every
// procedure of 002_procs.sql that reads a table, reached as the store
// reaches it, and the store's own Go statements beside them. A probe that
// writes runs inside a transaction rolled back after it, so the database
// keeps its size; the plans a connection caches survive the rollback, as
// they survive a commit.

// held is a store on a pool of one connection (lifetime, idle time and
// health check a day, so the pool never replaces it), auto_explain loaded
// and off, its notices collected with their context (the function and the
// line each nested statement ran in).
type held struct {
	pool    *pgxpool.Pool
	s       *postgres.CoordinationStore
	mu      sync.Mutex
	notices []*pgconn.Notice
}

func newHeld(t *testing.T, base *pgxpool.Pool) *held {
	t.Helper()
	ctx := context.Background()
	h := &held{}
	cfg := base.Config().Copy()
	cfg.MaxConns, cfg.MinConns = 1, 1
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime, cfg.HealthCheckPeriod = 24*time.Hour, 24*time.Hour, 24*time.Hour
	cfg.ConnConfig.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.notices = append(h.notices, n)
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		for _, set := range []string{`LOAD 'auto_explain'`, `SET auto_explain.log_min_duration = -1`, `SET auto_explain.log_analyze = on`,
			`SET auto_explain.log_timing = off`, `SET auto_explain.log_nested_statements = on`, `SET auto_explain.log_level = notice`,
			// the connection's temporary schema, made once and kept, as a
			// node's connection keeps it after its first fork: fork_session
			// makes a temporary table, and the first one a connection makes
			// creates its temporary schema, a change of pg_namespace that
			// invalidates every plan the connection holds (plancache.c,
			// PlanCacheSysCallback); in a transaction rolled back, as the
			// survey's are, the schema goes with it and every fork would
			// make it again, replanning every statement of the connection
			`CREATE TEMP TABLE IF NOT EXISTS survey_temp_schema (x int)`} {
			if _, err := c.Exec(ctx, set); err != nil {
				return err
			}
		}
		return nil
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(p.Close)
	h.pool = p
	h.s, err = postgres.NewCoordinationStore(ctx, p)
	require.NoError(t, err)
	return h
}

func (h *held) pid(t *testing.T) int {
	t.Helper()
	var pid int
	require.NoError(t, h.pool.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid))
	return pid
}

// explained is one plan auto_explain logged: the function it ran in ("" for
// a statement the store sent) and the plan.
type explained struct {
	fn, plan, where string
}

var (
	whereFnRe = regexp.MustCompile(`(?:PL/pgSQL function (\w+)\(|SQL function "(\w+)")`)
)

// explain is the plans of every statement run ran, nested ones included.
func (h *held) explain(t *testing.T, run func() error) ([]explained, error) {
	t.Helper()
	ctx := context.Background()
	_, err := h.pool.Exec(ctx, `SET auto_explain.log_min_duration = 0`)
	require.NoError(t, err)
	h.mu.Lock()
	h.notices = nil
	h.mu.Unlock()
	runErr := run()
	_, err = h.pool.Exec(ctx, `SET auto_explain.log_min_duration = -1`)
	require.NoError(t, err)
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []explained
	for _, n := range h.notices {
		if !strings.Contains(n.Message, "plan:") || strings.Contains(n.Message, "auto_explain.log_min_duration") {
			continue
		}
		fn := ""
		if m := whereFnRe.FindStringSubmatch(n.Where); m != nil {
			fn = m[1] + m[2]
		}
		out = append(out, explained{fn: fn, plan: n.Message, where: n.Where})
	}
	return out, runErr
}

// rollback runs f in a transaction on h's connection and rolls it back.
func (h *held) rollback(ctx context.Context, f func(tx pgx.Tx) error) error {
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // the rollback is the point
	return f(tx)
}

// probeArgs are the arguments a probe reads its subject with: the subject
// session (y0 in the young database, gs in the grown one) and its rows as
// the seed left them.
type probeArgs struct {
	c      *chat
	stream []int64 // the root's stream's positions, delivered or not
	last   int64   // its last reply, not delivered
	end    int64   // the session's last write end
	epoch  int64   // the root's epoch
	head   int64
	arc    domain.Archive
	page   []string // the ids of the app's newest 50 sessions, for a page's snapshot
}

// argsOf reads c's arguments through s (the seed's pool, not the probed
// connection).
func argsOf(t *testing.T, s *postgres.CoordinationStore, pool *pgxpool.Pool, c *chat) *probeArgs {
	t.Helper()
	ctx := context.Background()
	a := &probeArgs{c: c}
	rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: c.id, Stream: c.root, Delivered: true})
	require.NoError(t, err)
	for _, r := range rows {
		a.stream = append(a.stream, r.Pos)
	}
	require.GreaterOrEqual(t, len(a.stream), 3, "%s: its stream", c.id)
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: c.id})
	require.NoError(t, err)
	require.Len(t, backlog, 1, "%s: its last reply not delivered", c.id)
	a.last = backlog[0].Pos
	require.NoError(t, pool.QueryRow(ctx, `SELECT max(pos) FROM write_end WHERE session_id = $1`, c.id).Scan(&a.end))
	root, err := s.GetAgent(ctx, c.root)
	require.NoError(t, err)
	a.epoch = root.Epoch
	newest, err := s.FindSessions(ctx, domain.SessionFilter{App: "seed", Limit: 50})
	require.NoError(t, err)
	for _, ss := range newest {
		a.page = append(a.page, ss.ID)
	}
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{c.id}, Ledger: true, Outside: true, Bindings: true})
	require.NoError(t, err)
	a.head = snap.Head
	a.arc = domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := s.ActorLedger(ctx, c.id, ag.ID, 0, 0, false)
		require.NoError(t, err)
		a.arc.Index = append(a.arc.Index, domain.IndexRowsOf(ag.ID, own)...)
	}
	return a
}

// behind is the cursor n rows of the root's stream behind its last (0 when
// the stream holds fewer).
func (a *probeArgs) behind(n int) int64 {
	if len(a.stream) <= n {
		return 0
	}
	return a.stream[len(a.stream)-1-n]
}

// wideProbes are the probes of every session (or of an app's): their reads
// have no subject's rows to be held to.
var wideProbes = map[string]bool{
	"the sweeper's read": true, "_stream_backlog_general (every session from a cursor, no caller)": true,
	"claim_due_agents (the poll's claim)": true, "sweep (lifetimes)": true, "OwedLifecycleCalls, every session": true,
	"FindSessions, the app's newest 50": true, "ListPartitions": true, "v_due_work": true,
	"FindSessions, waiting now": true, "FindSessions, a text": true, "FindSessions, needing a human": true,
	"TallySessions, counts and buckets": true, "TallySessions, the facets": true, "TallySessions, the oldest": true,
	"TallySessions, by revision": true, "SessionSnapshot of a page of sessions": true,
}

// probe is one call of the survey.
type probe struct {
	name, path string
	run        func(ctx context.Context, h *held, a *probeArgs) error
}

// The paths the report groups the probes by.
const (
	pathCommit  = "1 a commit's path"
	pathStreams = "2 the pump, the heal, the sweeper"
	pathClaims  = "3 the claims and the poll"
	pathLedger  = "4 the ledger reads the console uses"
	pathViews   = "5 operator views"
	pathRest    = "6 the rest"
)

func execTx(sql string, args ...any) func(ctx context.Context, h *held, a *probeArgs) error {
	return func(ctx context.Context, h *held, a *probeArgs) error {
		return h.rollback(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, sql, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
			}
			rows.Close()
			return rows.Err()
		})
	}
}

// query runs sql on h's connection, reading every row.
func query(ctx context.Context, h *held, sql string, args ...any) error {
	rows, err := h.pool.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	rows.Close()
	return rows.Err()
}

func txQuery(ctx context.Context, tx pgx.Tx, sql string, args ...any) error {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
	}
	rows.Close()
	return rows.Err()
}

// commitProbe is a whole turn of the subject's root as a node makes it, in
// one transaction: the claim (claim_agent, the due batch, the resume
// steps), the commit of one step that consumes what is due and sends a
// reply to the outside, a note to its first child, a terminate to its
// second (_terminate_by), a spawn (with its binding), a fact, labels and a
// meter; then release_lease. (renew_leases is not in it: a procedure that COMMITs
// after each row cannot run inside the probe's transaction, and its own plan is
// asserted by plans.TestTheRenewalOfALeaseSeeksItsRowByKeyWithoutTheProceduresSetting.)
func commitProbe(ctx context.Context, h *held, a *probeArgs) error {
	now := surveyNow()
	c := a.c
	return h.rollback(ctx, func(tx pgx.Tx) error {
		cl, ok, err := postgres.ClaimAgentIn(ctx, tx, c.root, "n2", 30*time.Second, now)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("claim of %s refused", c.root)
		}
		child := domain.Agent{ID: c.id + "-new", SessionID: c.id, ParentID: c.root, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
		st := domain.Step{Recorded: []byte(`[{"probe":"commit"}]`), State: []byte(`{"probe":1}`), Done: true,
			Labels: map[string]string{"topic": "probe"}, Meter: domain.Meter{domain.CounterCostMicros: 5},
			Send: []domain.Send{
				{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"probe %s"}`, filler(c.id+"/probe")))},
				{To: domain.Address(c.children[0]), Type: string(domain.KindPeerMsg), Body: []byte(`{"text":"a note"}`)},
				{To: domain.Address(c.children[1]), Type: string(domain.KindTerminate), Body: []byte(`{"reason":"terminated"}`)},
				domain.SpawnSend(child, domain.Message{SessionID: c.id, ToAgent: child.ID, FromAgent: c.root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: now, CreatedAt: now}),
				domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
			}}
		for _, m := range cl.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if len(st.Consumed) == 0 {
			return fmt.Errorf("%s: nothing due", c.root)
		}
		sql, args, err := postgres.CommitCall(domain.StepCommit{AgentID: c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n2", Out: st}, now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `SELECT release_lease($1, $2)`, c.root, cl.Agent.Epoch)
		return err
	})
}

func killThen(then func(ctx context.Context, tx pgx.Tx, a *probeArgs) error) func(ctx context.Context, h *held, a *probeArgs) error {
	return func(ctx context.Context, h *held, a *probeArgs) error {
		return h.rollback(ctx, func(tx pgx.Tx) error {
			if err := txQuery(ctx, tx, `SELECT kill_subtree($1, $2)`, a.c.root, surveyNow()); err != nil {
				return err
			}
			return then(ctx, tx, a)
		})
	}
}

// probes is every probe of the survey.
func probes() []probe {
	now := surveyNow()
	return []probe{
		// a commit's path
		{"claim, commit, renew and release a turn", pathCommit, commitProbe},
		{"insert_message (a post)", pathCommit, func(ctx context.Context, h *held, a *probeArgs) error {
			sql, args := postgres.InsertMessageCall(domain.Message{ID: "probe-post", SessionID: a.c.id, ToAgent: a.c.root, Kind: domain.KindUserMsg,
				Payload: []byte(`{"text":"a probe"}`), DeliverAt: now, CreatedAt: now}, now)
			return execTx(sql, args...)(ctx, h, a)
		}},
		{"mark_delivered (the pump's mark)", pathCommit, func(ctx context.Context, h *held, a *probeArgs) error {
			return execTx(`SELECT mark_delivered($1, $2, $3)`, a.c.root+":stream", a.last, now)(ctx, h, a)
		}},
		{"PeekDue (due_messages)", pathCommit, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.PeekDue(ctx, a.c.root, now)
			return err
		}},
		// the pump, the heal, the sweeper
		{"the pump's read (StreamBacklog of a session)", pathStreams, pumpProbe},
		{"a heal one row behind", pathStreams, healProbe(1)},
		{"a heal 100 rows behind", pathStreams, healProbe(100)},
		{"the sweeper's read", pathStreams, sweeperProbe},
		{"_stream_backlog_general (every session from a cursor, no caller)", pathStreams, func(ctx context.Context, h *held, a *probeArgs) error {
			return query(ctx, h, `SELECT * FROM stream_backlog('', '', $1, true, NULL, 100)`, a.behind(1))
		}},
		{"OutsideSince one row behind", pathStreams, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.OutsideSince(ctx, a.c.id, a.behind(1), 0)
			return err
		}},
		{"OutsideSince from 0, limit 50", pathStreams, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.OutsideSince(ctx, a.c.id, 0, 50)
			return err
		}},
		// the claims and the poll
		{"claim_due_agents (the poll's claim)", pathClaims, func(ctx context.Context, h *held, a *probeArgs) error {
			return h.rollback(ctx, func(tx pgx.Tx) error {
				_, err := postgres.ClaimDueIn(ctx, tx, "n2", 30*time.Second, 256, now)
				return err
			})
		}},
		{"sweep (lifetimes)", pathClaims, execTx(`SELECT sweep($1)`, now)},
		{"OwedLifecycleCalls, every session", pathClaims, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.OwedLifecycleCalls(ctx, "", 100)
			return err
		}},
		{"OwedLifecycleCalls, one session", pathClaims, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.OwedLifecycleCalls(ctx, a.c.id, 100)
			return err
		}},
		// the ledger reads the console uses
		{"a follower's ledger read one turn behind (SessionSnapshot)", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := domain.SessionSnapshotOf(ctx, h.s, domain.SnapshotQuery{SessionIDs: []string{a.c.id}, Ledger: true, AfterPos: a.behind(1), Limit: 200, Steps: true})
			return err
		}},
		{"a follower's ledger read at the tip (SessionSnapshot)", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := domain.SessionSnapshotOf(ctx, h.s, domain.SnapshotQuery{SessionIDs: []string{a.c.id}, Ledger: true, AfterPos: a.head, Limit: 200, Steps: true})
			return err
		}},
		{"LedgerSince from 0, a page of 200", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.LedgerSince(ctx, a.c.id, 0, 200)
			return err
		}},
		{"LedgerEvents", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.LedgerEvents(ctx, a.c.id, nil, 0, 0)
			return err
		}},
		{"Activity's steps (SessionSnapshot, every step)", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := domain.SessionSnapshotOf(ctx, h.s, domain.SnapshotQuery{SessionIDs: []string{a.c.id}, Steps: true})
			return err
		}},
		{"SessionSnapshot's wakes, outside, bindings and events", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := domain.SessionSnapshotOf(ctx, h.s, domain.SnapshotQuery{SessionIDs: []string{a.c.id}, Wakes: true, Outside: true, OutsideLimit: 50, Bindings: true,
				EventKinds: []string{domain.LedgerEventGuardrailWarn}})
			return err
		}},
		{"the actor ledger back from its head, a page of 50", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.ActorLedger(ctx, a.c.id, a.c.root, 0, 50, true)
			return err
		}},
		{"the actor ledger from its start, a page of 50", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.ActorLedger(ctx, a.c.id, a.c.root, 1, 50, false)
			return err
		}},
		{"LoadSteps", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.LoadSteps(ctx, a.c.root, a.epoch)
			return err
		}},
		{"GetSession, GetAgent, ListAgents, ListBindings", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			if _, err := h.s.GetSession(ctx, a.c.id); err != nil {
				return err
			}
			if _, err := h.s.GetAgent(ctx, a.c.root); err != nil {
				return err
			}
			if _, err := h.s.ListAgents(ctx, a.c.id); err != nil {
				return err
			}
			_, err := h.s.ListBindings(ctx, a.c.id)
			return err
		}},
		{"FindSessions, the app's newest 50", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.FindSessions(ctx, domain.SessionFilter{App: "seed", Limit: 50})
			return err
		}},
		{"FindSessions, waiting now", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.FindSessions(ctx, domain.SessionFilter{App: "seed", States: []string{"waiting"}, Now: surveyNow(), Limit: 50})
			return err
		}},
		{"FindSessions, a text", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.FindSessions(ctx, domain.SessionFilter{App: "seed", Text: "y", Limit: 50})
			return err
		}},
		{"FindSessions, needing a human", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.FindSessions(ctx, domain.SessionFilter{App: "seed", NeedsMe: true, Now: surveyNow(), Limit: 50})
			return err
		}},
		{"TallySessions, counts and buckets", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.TallySessions(ctx, domain.SessionFilter{App: "seed", Now: surveyNow()},
				domain.TallyQuery{Counts: true, From: surveyNow().Add(-24 * time.Hour), Step: time.Hour})
			return err
		}},
		{"TallySessions, the facets", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.TallySessions(ctx, domain.SessionFilter{App: "seed"}, domain.TallyQuery{Facets: true})
			return err
		}},
		{"TallySessions, the oldest", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.TallySessions(ctx, domain.SessionFilter{App: "seed"}, domain.TallyQuery{Oldest: true})
			return err
		}},
		{"TallySessions, by revision", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.TallySessions(ctx, domain.SessionFilter{App: "seed"}, domain.TallyQuery{ByRevision: true})
			return err
		}},
		{"SessionSnapshot of a page of sessions", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.SessionSnapshot(ctx, domain.SnapshotQuery{SessionIDs: a.page, EventKinds: []string{domain.LedgerEventPark}})
			return err
		}},
		{"ListPartitions", pathLedger, func(ctx context.Context, h *held, a *probeArgs) error {
			_, err := h.s.ListPartitions(ctx, "seed")
			return err
		}},
		// operator views
		{"v_due_work", pathViews, func(ctx context.Context, h *held, a *probeArgs) error {
			return query(ctx, h, `SELECT agent_id, due_count FROM v_due_work`)
		}},
		{"v_residency of a session", pathViews, func(ctx context.Context, h *held, a *probeArgs) error {
			return query(ctx, h, `SELECT agent_id, residency FROM v_residency WHERE session_id = $1`, a.c.id)
		}},
		{"v_session_forest of a session", pathViews, func(ctx context.Context, h *held, a *probeArgs) error {
			return query(ctx, h, `SELECT agent_id, depth FROM v_session_forest WHERE session_id = $1`, a.c.id)
		}},
		{"v_bindings of a session", pathViews, func(ctx context.Context, h *held, a *probeArgs) error {
			return query(ctx, h, `SELECT binding_id FROM v_bindings WHERE session_id = $1`, a.c.id)
		}},
		{"v_conversation_flow of a session, a page", pathViews, func(ctx context.Context, h *held, a *probeArgs) error {
			return query(ctx, h, `SELECT pos, entry FROM v_conversation_flow WHERE session_id = $1 AND pos > $2 ORDER BY pos LIMIT 200`, a.c.id, a.behind(1))
		}},
		// the rest
		{"create_session", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			root := domain.Agent{ID: "probe-new-root", SessionID: "probe-new", DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
				Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
			sql, args, err := postgres.CreateSessionCall(domain.Session{ID: "probe-new", EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: now,
				Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}, ExternalID: "probe-ext",
				Participants: []domain.Participant{{ID: "p1", Role: "customer", Audience: "anonymous", JoinedAt: now}}}, []domain.Agent{root},
				[]domain.Message{{ID: "probe-new-boot", SessionID: "probe-new", ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: now, CreatedAt: now}}, nil)
			if err != nil {
				return err
			}
			return execTx(sql, args...)(ctx, h, a)
		}},
		{"ensure_root_instance", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			inst := domain.Agent{ID: a.c.id + "-inst", SessionID: a.c.id, DefinitionURN: "seed:inst:1", Status: domain.AgentInitializing, State: []byte(`{}`),
				Name: "inst[k1]", InstanceKey: "k1", MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
			sql, args, err := postgres.EnsureRootInstanceCall(domain.RootInstance{Agent: inst, Definition: "inst",
				Boot: domain.Message{ID: inst.ID + "-boot", SessionID: a.c.id, ToAgent: inst.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: now, CreatedAt: now}}, now)
			if err != nil {
				return err
			}
			return execTx(sql, args...)(ctx, h, a)
		}},
		{"join_participant, identify_participant, leave_participant", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			return h.rollback(ctx, func(tx pgx.Tx) error {
				p, err := json.Marshal(domain.Participant{Role: "customer", Audience: "anonymous", JoinedAt: now})
				if err != nil {
					return err
				}
				var raw []byte
				if err := tx.QueryRow(ctx, `SELECT join_participant($1, $2::jsonb, $3)`, a.c.id, string(p), 0).Scan(&raw); err != nil {
					return err
				}
				var got domain.Participant
				if err := json.Unmarshal(raw, &got); err != nil {
					return err
				}
				if err := txQuery(ctx, tx, `SELECT identify_participant($1, $2, $3, $4, $5::jsonb, $6)`, a.c.id, got.ID, "probe-subject", "customer", `[]`, now); err != nil {
					return err
				}
				return txQuery(ctx, tx, `SELECT leave_participant($1, $2, $3)`, a.c.id, got.ID, now)
			})
		}},
		{"append_events", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			return execTx(`SELECT append_events($1, $2::jsonb, $3)`, a.c.id, `[{"agent_id":"","kind":"note","payload":{}}]`, now)(ctx, h, a)
		}},
		{"advance_clock", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			return execTx(`SELECT offset_ms, due FROM advance_clock($1, $2, $3)`, a.c.id, int64(1000), now)(ctx, h, a)
		}},
		{"set_caps, the session's and an actor's", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			return h.rollback(ctx, func(tx pgx.Tx) error {
				if err := txQuery(ctx, tx, `SELECT set_caps($1, $2, $3::jsonb)`, a.c.id, "", `[]`); err != nil {
					return err
				}
				return txQuery(ctx, tx, `SELECT set_caps($1, $2, $3::jsonb)`, a.c.id, a.c.root, `[]`)
			})
		}},
		{"terminate_subtree (a child)", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			return execTx(`SELECT terminate_subtree($1, $2)`, a.c.children[2], now)(ctx, h, a)
		}},
		{"terminate_session", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			return execTx(`SELECT terminate_session($1, $2)`, a.c.id, now)(ctx, h, a)
		}},
		{"kill_subtree, then archive_session", pathRest, killThen(func(ctx context.Context, tx pgx.Tx, a *probeArgs) error {
			var head int64
			if err := tx.QueryRow(ctx, `SELECT session_head($1)`, a.c.id).Scan(&head); err != nil {
				return err
			}
			rec, err := json.Marshal(domain.SessionArchive{Ref: "probe-art", Size: 1, Head: head, At: now})
			if err != nil {
				return err
			}
			return txQuery(ctx, tx, `SELECT archive_session($1, $2::jsonb, $3, $4)`, a.c.id, string(rec), head, now)
		})},
		{"kill_subtree, then delete_session", pathRest, killThen(func(ctx context.Context, tx pgx.Tx, a *probeArgs) error {
			return txQuery(ctx, tx, `SELECT delete_session($1)`, a.c.id)
		})},
		{"fork_session at the last write", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			cmd := domain.ForkCmd{From: a.c.id, At: a.end, NewID: a.c.id + "-fork", AgentIDs: map[string]string{}, BindingIDs: map[string]string{a.c.id + "-sub": a.c.id + "-fork-sub"}, By: "op"}
			for _, id := range a.c.agents() {
				cmd.AgentIDs[id] = id + "-f"
			}
			sql, args := postgres.ForkCall(cmd, now)
			return execTx(sql, args...)(ctx, h, a)
		}},
		{"import_session of the session's archive", pathRest, func(ctx context.Context, h *held, a *probeArgs) error {
			cmd := domain.ImportCmd{Archive: a.arc, NewID: a.c.id + "-imp", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op"}
			for _, ag := range a.arc.Actors {
				cmd.AgentIDs[ag.ID] = ag.ID + "-i"
			}
			for _, b := range a.arc.Bindings {
				cmd.BindingIDs[b.ID] = b.ID + "-i"
			}
			return h.rollback(ctx, func(tx pgx.Tx) error { return postgres.ImportIn(ctx, tx, cmd, now) })
		}},
	}
}

func pumpProbe(ctx context.Context, h *held, a *probeArgs) error {
	_, err := h.s.StreamBacklog(ctx, domain.StreamQuery{Session: a.c.id, Limit: 500})
	return err
}

func healProbe(n int) func(ctx context.Context, h *held, a *probeArgs) error {
	return func(ctx context.Context, h *held, a *probeArgs) error {
		_, err := h.s.StreamBacklog(ctx, domain.StreamQuery{Session: a.c.id, Stream: a.c.root, After: a.behind(n), Delivered: true, Limit: 100})
		return err
	}
}

func sweeperProbe(ctx context.Context, h *held, a *probeArgs) error {
	_, err := h.s.StreamBacklog(ctx, domain.StreamQuery{OlderThan: surveyNow().Add(-time.Minute), Limit: 500})
	return err
}

// ---- reading a plan -------------------------------------------------------

var (
	scanNodeRe = regexp.MustCompile(`^(\s*)(?:->\s+)?((?:Parallel )?(?:Seq Scan|Index Scan Backward|Index Scan|Index Only Scan Backward|Index Only Scan|Bitmap Heap Scan|Tid Range Scan|Tid Scan|Sample Scan))(?: using (\S+))? on (\S+)(?: (\w+))?\s+\(cost=[^)]*\)\s+\((?:actual rows=([0-9.]+) loops=([0-9]+)|actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9.]+) loops=([0-9]+)|(never executed))\)`)
	removedRe  = regexp.MustCompile(`Rows Removed by (?:Filter|Index Recheck): ([0-9.]+)`)
)

// scanRead is one read of a table in a plan: the node, the rows it read
// (rows out and rows its filters removed, times its loops).
type scanRead struct {
	node, table string
	read        float64
	rows, rem   float64
	loops       int
}

func (r scanRead) String() string {
	return fmt.Sprintf("%s: %s read = (%s + %s removed) × %d", r.node, fmtN(r.read), fmtN(r.rows), fmtN(r.rem), r.loops)
}

func fmtN(f float64) string {
	n := int64(f + 0.5)
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// scanReads is every executed read of a table in plan.
func scanReads(plan string) []scanRead {
	lines := strings.Split(plan, "\n")
	var out []scanRead
	for i, l := range lines {
		m := scanNodeRe.FindStringSubmatch(l)
		if m == nil || m[10] != "" {
			continue
		}
		rows, loopsS := m[6], m[7]
		if rows == "" {
			rows, loopsS = m[8], m[9]
		}
		r := scanRead{table: m[4]}
		r.rows, _ = strconv.ParseFloat(rows, 64)
		r.loops, _ = strconv.Atoi(loopsS)
		indent := len(m[1])
		for _, d := range lines[i+1:] {
			if strings.Contains(d, "->") || planLineRe.MatchString(d) {
				break
			}
			if len(d)-len(strings.TrimLeft(d, " ")) <= indent && strings.TrimSpace(d) != "" {
				break
			}
			if rm := removedRe.FindStringSubmatch(d); rm != nil {
				v, _ := strconv.ParseFloat(rm[1], 64)
				r.rem += v
			}
		}
		r.read = (r.rows + r.rem) * float64(r.loops)
		node := m[2]
		if m[3] != "" {
			node += " using " + m[3]
		}
		r.node = node + " on " + m[4]
		out = append(out, r)
	}
	return out
}

// redFraction is the share of a table's rows one loop of a node reads
// past which the survey calls the read in proportion to the table: a
// sequential scan reads all of it every loop, an index probe of one
// session's rows a small share, a key's probe one row a loop however many
// loops (TestTheYoungPlansOfEveryProcedureUsedGrown's doc). redMinRows is
// the least a red read reads in all, so a table of a few dozen rows read
// whole is not called red. An executed sequential scan of a table holding
// redMinRows rows or more is red by its shape, whatever it read this once:
// one that stops at its first match (a foreign key's check, LIMIT 1) reads
// as far into the heap as the row happens to lie.
const (
	redFraction = 0.10
	redMinRows  = 200
)

// cellOf is one statement's verdict in one run: the worst read of a table
// it made (the largest share of a table one loop reads), red when that
// share is at least redFraction and the read at least redMinRows rows in
// all; and the read that took most past the subject's own rows of its
// table (past: more than twice them and 100 rows more), for a probe of one
// session.
type cellOf struct {
	red     bool
	worst   scanRead
	share   float64
	past    scanRead
	pastOwn float64 // that read's own rows; -1 for none past
	runs    int
	who     map[string]bool
}

// statementKey names a survey cell: the function the statement ran in, its
// text's first 90 characters (to read), and a short hash of the whole text,
// so that one cell is one statement and never two that open alike (until
// K-25's remainder, 2026-11-16, the key was the first 90 characters alone,
// and nine statements in four cells shared a cell with another: a cell's red
// verdict could belong to either).
func statementKey(fn string, plan string) string {
	sum := sha256.Sum256([]byte(queryText(plan)))
	return fn + " | " + marker(plan) + " #" + hex.EncodeToString(sum[:3])
}

// tally folds one probe's plans into cells by (function, statement); own
// is the subject's rows in each table, nil for a probe of every session.
func tally(cells map[string]*cellOf, probe string, plans []explained, tableRows, own map[string]float64) {
	for _, e := range plans {
		reads := scanReads(e.plan)
		if len(reads) == 0 {
			continue
		}
		fn := e.fn
		if fn == "" {
			fn = "(the store's statement)"
		}
		key := statementKey(fn, e.plan)
		c, ok := cells[key]
		if !ok {
			c = &cellOf{who: map[string]bool{}, share: -1, pastOwn: -1}
			cells[key] = c
		}
		c.runs++
		c.who[probe] = true
		for _, r := range reads {
			n := tableRows[r.table]
			share := 0.0
			if n > 0 && r.loops > 0 {
				share = r.read / float64(r.loops) / n
			}
			if share > c.share || (share == c.share && r.read > c.worst.read) {
				c.share, c.worst = share, r
			}
			if (share >= redFraction && r.read >= redMinRows) || (strings.HasPrefix(r.node, "Seq Scan") && n >= redMinRows) {
				c.red = true
			}
			if own != nil {
				o := own[r.table]
				if r.read > 2*o+100 && (c.pastOwn < 0 || r.read-o > c.past.read-c.pastOwn) {
					c.past, c.pastOwn = r, o
				}
			}
		}
	}
}

// ownRows is the subject session's rows in each table: its own row, its
// agents, and every row keyed by its session or one of its agents; the
// blobs its steps and outbox rows name.
func ownRows(t *testing.T, pool *pgxpool.Pool, session string) map[string]float64 {
	t.Helper()
	ctx := context.Background()
	q := map[string]string{
		"session":         `SELECT count(*) FROM session WHERE id = $1`,
		"agent":           `SELECT count(*) FROM agent WHERE session_id = $1`,
		"binding":         `SELECT count(*) FROM binding WHERE session_id = $1`,
		"message":         `SELECT count(*) FROM message WHERE session_id = $1`,
		"ledger_event":    `SELECT count(*) FROM ledger_event WHERE session_id = $1`,
		"write_end":       `SELECT count(*) FROM write_end WHERE session_id = $1`,
		"lifecycle_call":  `SELECT count(*) FROM lifecycle_call WHERE session_id = $1`,
		"outbox_event":    `SELECT count(*) FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1`,
		"turn_step":       `SELECT count(*) FROM turn_step o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1`,
		"actor_ledger":    `SELECT count(*) FROM actor_ledger o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1`,
		"agent_open_turn": `SELECT count(*) FROM agent_open_turn o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1`,
		"ledger_origin":   `SELECT 0 WHERE $1 <> ''`,
		// a partition's mark is its app's and partition's, not a session's
		"partition_erasing": `SELECT 0 WHERE $1 <> ''`,
		"ledger_blob": `SELECT count(DISTINCT r) FROM (SELECT t.entries_ref AS r FROM turn_step t JOIN agent a ON a.id = t.agent_id WHERE a.session_id = $1
			UNION ALL SELECT o.payload_ref FROM outbox_event o JOIN agent a ON a.id = o.agent_id WHERE a.session_id = $1) x`,
	}
	out := map[string]float64{}
	for tb, sql := range q {
		var n int64
		require.NoError(t, pool.QueryRow(ctx, sql, session).Scan(&n), tb)
		out[tb] = float64(n)
	}
	for _, tb := range planTables(t, pool) {
		_, ok := out[tb.Name]
		require.True(t, ok, "the subject's rows of %s: a table added to the schema is counted here", tb.Name)
	}
	return out
}

// tableRowCounts is every table of the schema and its rows now.
func tableRowCounts(t *testing.T, pool *pgxpool.Pool) map[string]float64 {
	t.Helper()
	ctx := context.Background()
	out := map[string]float64{}
	for _, tb := range planTables(t, pool) {
		var n int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{tb.Name}.Sanitize()).Scan(&n))
		out[tb.Name] = float64(n)
	}
	return out
}

// sortedKeys is m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
