package postgres

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/domain"
)

// CommitCall is commitCall, for a test that runs a commit inside a
// transaction of its own (to hold it open while another call runs).
var CommitCall = commitCall

// BetweenLedgerReads runs f between the statements LedgerSince makes, for
// a test that lands a commit there.
func (s *CoordinationStore) BetweenLedgerReads(f func()) { s.betweenLedgerReads = f }

// BetweenSnapshotReads runs f between SessionSnapshot's read of the ledger
// and its reads of the rest, and waits for the channel it returns: a test
// lands a commit there (coordtest SessionSnapshotIsOneRead).
func (s *CoordinationStore) BetweenSnapshotReads(f func() <-chan struct{}) {
	s.betweenSnapshotReads = f
}

// ActorLedgerQuery is ActorLedger's statement and its arguments, for a test
// that reads its plan.
var ActorLedgerQuery = actorLedgerQuery

// StepsQuery is the snapshot's statement for every step of a session, or
// of a window of time, and its arguments, and
// StepRowsQuery the ledger read's statement of its step rows (whose steps
// are a ledger page's), for a test that reads their plans.
var (
	StepsQuery    = stepsQuery
	StepRowsQuery = stepRowsQuery
)

// MapErr is mapErr, for a test that maps an error a real call produced.
var MapErr = mapErr

// DropWatches terminates the backends of this database that LISTEN (the
// watches' own connections; the pool's are left alone), as a dropped
// connection would end them (coordtest ALostWatchClosesAndANewOneHears).
func (s *CoordinationStore) DropWatches() {
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND query LIKE 'LISTEN %'`); err != nil {
		panic(err)
	}
}

// The calls the young-plan survey (youngplan_survey_test.go) makes inside a
// transaction it rolls back, so a database stays the size it was made at
// while every write procedure is planned and run on it: each is the
// statement and the arguments the store's method of the same name sends,
// built by the store's own encoders, or the method's reads made on the
// transaction.

// CreateSessionCall is CreateSession's statement and arguments.
func CreateSessionCall(ses domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) (string, []any, error) {
	binds, err := toBindingsJSON(bindings)
	if err != nil {
		return "", nil, err
	}
	rootsJSON := make([]agentJSON, 0, len(roots))
	for _, a := range roots {
		rootsJSON = append(rootsJSON, toAgentJSON(a))
	}
	bootsJSON := make([]messageJSON, 0, len(boots))
	for _, m := range boots {
		bootsJSON = append(bootsJSON, toMessageJSON(m))
	}
	return `SELECT create_session($1::jsonb, $2::jsonb, $3::jsonb, $4::jsonb)`,
		[]any{mustJSON(toSessionJSON(ses)), mustJSON(rootsJSON), mustJSON(bootsJSON), mustJSON(binds)}, nil
}

// EnsureRootInstanceCall is EnsureRootInstance's statement and arguments.
func EnsureRootInstanceCall(inst domain.RootInstance, now time.Time) (string, []any, error) {
	binds, err := toBindingsJSON(inst.Bindings)
	if err != nil {
		return "", nil, err
	}
	return `SELECT e.created, ` + prefixed("(e.agent_row).", agentCols) + `
			FROM ensure_root_instance($1::jsonb, $2, $3::jsonb, $4::jsonb, $5) e`,
		[]any{mustJSON(toAgentJSON(inst.Agent)), inst.Definition, mustJSON(toMessageJSON(inst.Boot)), mustJSON(binds), now}, nil
}

// InsertMessageCall is InsertMessage's statement and arguments.
func InsertMessageCall(m domain.Message, now time.Time) (string, []any) {
	return `SELECT seq, stored FROM insert_message($1::jsonb, $2)`, []any{mustJSON(toMessageJSON(m)), now}
}

// ForkCall is ForkSession's statement and arguments.
func ForkCall(cmd domain.ForkCmd, now time.Time) (string, []any) {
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
	var asOf *time.Time
	if !cmd.AsOf.IsZero() {
		at := cmd.AsOf.UTC()
		asOf = &at
	}
	return `SELECT ` + sessionCols + ` FROM fork_session($1, $2, $3, $4::jsonb, $5::jsonb, $6::jsonb, $7::jsonb, $8, $9, $10::jsonb, $11::text, $12, $13::jsonb, $14::jsonb)`,
		[]any{cmd.From, cmd.At, cmd.NewID, mustJSON(agents), mustJSON(binds), mustJSON(states), jsonArg(cmd.Params), cmd.By, now, nil, string(cmd.Kind.OrLive()), asOf, mustJSON(orNoCaps(cmd.Caps)), stateHashesArg(cmd.StateHashes)}
}

// ImportIn is ImportSession made on tx: its positions drawn there, its
// rows written by import_session there.
func ImportIn(ctx context.Context, tx pgx.Tx, cmd domain.ImportCmd, now time.Time) error {
	q, args, err := ImportCall(ctx, tx, cmd, now)
	if err != nil {
		return err
	}
	_, err = scanSession(tx.QueryRow(ctx, q, args...))
	return err
}

// ImportCall is ImportSession's statement and arguments, its positions
// drawn on db (which does not run the statement).
func ImportCall(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, cmd domain.ImportCmd, now time.Time) (string, []any, error) {
	n := int64(0)
	if _, err := domain.PlanImport(cmd, now, func() int64 { n++; return n }); err != nil {
		return "", nil, err
	}
	var positions []int64
	if err := db.QueryRow(ctx, `SELECT coalesce(array_agg(p), '{}') FROM (SELECT nextval('ledger_pos') AS p FROM generate_series(1, $1::bigint)) x`, n).Scan(&positions); err != nil {
		return "", nil, err
	}
	sort.Slice(positions, func(i, j int) bool { return positions[i] < positions[j] })
	i := 0
	plan, err := domain.PlanImport(cmd, now, func() int64 { p := positions[i]; i++; return p })
	if err != nil {
		return "", nil, err
	}
	calls := domain.ImportCallsOf(plan.Session, cmd, domain.ImportRenames(cmd, plan.Agents))
	if plan.Session.Status == domain.SessionClosed {
		calls = append(calls, domain.LifecycleCallsOf(plan.Session, domain.ModuleSessionClosed, nil)...)
	}
	rows, err := importRows(plan, calls)
	if err != nil {
		return "", nil, err
	}
	return `SELECT ` + sessionCols + ` FROM import_session($1::jsonb, $2::jsonb, $3::jsonb, $4::jsonb, $5::jsonb, $6::jsonb, $7::jsonb, $8::jsonb, $9::jsonb, $10::jsonb)`,
		[]any{rows.session, rows.agents, rows.messages, rows.steps, rows.outbox, rows.events, rows.bindings, rows.index, rows.ends, rows.calls}, nil
}

// ClaimAgentIn is ClaimAgent's reads made on tx: claim_agent, then the
// due batch and the resume steps of a won claim.
func ClaimAgentIn(ctx context.Context, tx pgx.Tx, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	c, err := scanClaim(tx.QueryRow(ctx, `SELECT `+claimCols+` FROM claim_agent($1, $2, $3, $4) c`, agentID, node, interval(ttl), now))
	if err != nil || !c.claimed {
		return domain.Claim{}, false, err
	}
	c.dueAt = now
	claim, err := fillClaim(ctx, tx, c)
	return claim, err == nil, err
}

// ClaimDueIn is ClaimDue's reads made on tx.
func ClaimDueIn(ctx context.Context, tx pgx.Tx, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	rows, err := tx.Query(ctx, `SELECT `+claimCols+` FROM claim_due_agents($1, $2, $3, $4) c`, node, interval(ttl), limit, now)
	if err != nil {
		return nil, err
	}
	won, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (claimRow, error) { return scanClaim(r) })
	if err != nil {
		return nil, err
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
	return out, nil
}

// TTLArg is a duration as the procedures' interval argument.
func TTLArg(d time.Duration) any { return interval(d) }

// OnWorkWatch has f handed the mailbox of every work watch the store opens
// from now on, so a test waits on its pump's end (domain.NoticeMailbox.Done).
func (s *CoordinationStore) OnWorkWatch(f func(*domain.NoticeMailbox)) { s.watchHook = f }
