//go:build integration

package plans_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// A commit's path reads two tables whole (docs/tasks.md K-19,
// docs/read-write.md §4.6, *A plan made young and kept*): the check that a
// binding's id is free, which the commit that spawns an actor with a
// binding, a subscription, a session's create, an instance, a fork and an
// import all run, and the reason a session that closes was ended, which
// the commit that closes its last actor runs. The first was planned as a
// hashed subplan over the whole binding table for each call (a bitmap
// heap scan of every row, though binding's key serves each probe), the
// second as a walk of message_pkey over every message older than the
// entry root's first terminate (no index of message holds the terminates
// by actor). These tests read the plans on a database the store wrote, in
// the plan a connection keeps, the generic one and the first call, with no
// statistics and after ANALYZE.

// commitReadsSeed is a database written through the store: sessions that
// hold commitBindings bindings and commitMessages messages in all, then a
// session whose entry root has been through a long conversation (its own
// messages, all consumed) and heard two terminates, its other root one.
// The terminates are the newest rows of the table, so a walk of the table
// by position finds them last. It returns the session that closes.
const (
	commitBindings = 3000
	commitMessages = 3000
	subjectChat    = 400
)

func commitReadsSeed(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	ctx := context.Background()
	pool := newPlanPool(t)
	s, err := postgres.NewCoordinationStore(ctx, pool)
	require.NoError(t, err)
	at := coordtest.T0()
	root := func(session, name string) domain.Agent {
		return domain.Agent{ID: session + "-" + name, SessionID: session, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing,
			State: []byte(`{}`), MaxLifetimeAt: at.Add(24 * time.Hour), CreatedAt: at}
	}
	create := func(session string, msgs, binds int) {
		one, two := root(session, "one"), root(session, "two")
		boots := []domain.Message{
			{ID: session + "-boot-1", SessionID: session, ToAgent: one.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
			{ID: session + "-boot-2", SessionID: session, ToAgent: two.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at},
		}
		for i := range msgs {
			boots = append(boots, domain.Message{ID: fmt.Sprintf("%s-msg-%d", session, i), SessionID: session, ToAgent: one.ID, Kind: domain.KindUserMsg,
				Payload: []byte(fmt.Sprintf(`{"text":"%s %d"}`, session, i)), DeliverAt: at, CreatedAt: at})
		}
		var bindings []domain.Binding
		for i := range binds {
			bindings = append(bindings, domain.Binding{ID: fmt.Sprintf("%s-b%d", session, i), Session: session,
				Source: domain.BindingSource{Kind: domain.BindActor, Actor: one.ID}, Types: []string{"reply"},
				Target: domain.BindingTarget{Actor: two.ID}, Made: domain.MadeByDefinition})
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: session, EntryAgent: one.ID, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{one, two}, boots, bindings))
	}
	const chunk = 500
	for i := range commitBindings / chunk {
		create(fmt.Sprintf("bulk-%d", i), commitMessages/(commitBindings/chunk), chunk)
	}
	const subject = "subject"
	create(subject, subjectChat, 0)
	term := func(session, to, id, reason string) {
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: id, SessionID: session, ToAgent: to, Kind: domain.KindTerminate,
			Payload: []byte(reason), DeliverAt: at, CreatedAt: at}, at)
		require.NoError(t, err)
	}
	term(subject, subject+"-two", subject+"-t0", `{"reason":"failed"}`)
	term(subject, subject+"-one", subject+"-t1", `{"reason":"resolved"}`)
	term(subject, subject+"-one", subject+"-t2", `{"reason":"max_lifetime"}`)
	// every message of the session consumed, and its actors closed: what a
	// session that is about to close holds (the close's own write is what
	// the tests call, and undo)
	_, err = pool.Exec(ctx, `UPDATE message SET processed_at = $2 WHERE session_id = $1`, subject, at)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE agent SET status = 'closed' WHERE session_id = $1`, subject)
	require.NoError(t, err)
	// a call that runs _maybe_close_session as the commit does and takes the
	// close back, so that it can run again on the same connection
	_, err = pool.Exec(ctx, `CREATE OR REPLACE FUNCTION _plan_test_close(p_session text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    BEGIN
        PERFORM _maybe_close_session(p_session, now());
        RAISE EXCEPTION 'undo the close' USING ERRCODE = 'ZZ001';
    EXCEPTION WHEN SQLSTATE 'ZZ001' THEN NULL;
    END;
END;
$$`)
	require.NoError(t, err)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM binding`).Scan(&n))
	require.Equal(t, commitBindings, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM message`).Scan(&n))
	require.GreaterOrEqual(t, n, commitMessages+subjectChat)
	return pool, subject
}

// rowsRead is the rows a node read: its rows and those its filter removed,
// each by its loops.
func rowsRead(node string) int {
	var rows, loops int
	m := planRowsRe.FindStringSubmatch(node)
	if m == nil {
		return -1
	}
	fmt.Sscan(m[1], &rows)
	fmt.Sscan(m[2], &loops)
	removed := 0
	if r := removedByFilter.FindStringSubmatch(node); r != nil {
		fmt.Sscan(r[1], &removed)
	}
	return (rows + removed) * loops
}

// The duplicate check of _check_bindings probes binding by its key once
// per binding it checks: the rows it reads are in proportion to the
// bindings checked and not to the table, and no hashed subplan holds the
// table, in the first call's plan, the kept one and the generic one, with
// no statistics and after ANALYZE, on a database of commitBindings
// bindings.
func TestTheDuplicateCheckOfBindingsProbesTheTableByKey(t *testing.T) {
	pool, subject := commitReadsSeed(t)
	call := `SELECT _check_bindings($1::jsonb, $2, ARRAY['x']::text[])`
	// a binding that checks nothing against the agent table: its refs are
	// known, so only the duplicate check reads binding
	known := []map[string]string{{"id": "new-1", "target_actor": "x"}, {"id": "new-2", "target_actor": "x"}, {"id": "new-3", "target_actor": "x"}}
	body, err := json.Marshal(known)
	require.NoError(t, err)
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		first, kept, generic := plantest.ProcedurePlans(t, pool, call, string(body), subject).Of(t, "FROM binding x")
		for _, p := range []struct{ which, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
			name := way + ", " + p.which
			t.Logf("%s:\n%s", name, p.plan)
			nodes := nodesOn(p.plan, "binding")
			require.NotEmpty(t, nodes, "%s: a read of binding", name)
			assert.NotContains(t, strings.ToLower(p.plan), "hashed subplan", "%s: the table hashed", name)
			for _, n := range nodes {
				assert.NotContains(t, n, "Seq Scan", "%s: binding scanned: %s", name, n)
				assert.NotContains(t, n, "Bitmap", "%s: a bitmap of binding: %s", name, n)
				assert.Contains(t, n, "binding_pkey", "%s: binding sought by its key: %s", name, n)
				got := rowsRead(n)
				require.GreaterOrEqual(t, got, 0, "%s: the node's rows: %s", name, n)
				assert.LessOrEqual(t, got, len(known), "%s: no more rows than the bindings checked: %s", name, n)
			}
		}
	})
}

// The reason a session ended is read from the entry root's terminate
// messages alone: the rows the statement reads are no more than the
// terminates that root heard (two), whatever the table and the session
// hold, in the three plans, with no statistics and after ANALYZE, on a
// database of commitMessages messages and an entry root whose own
// conversation is subjectChat of them, consumed.
func TestTheReasonASessionEndedIsReadFromTheEntryRootsTerminatesAlone(t *testing.T) {
	pool, subject := commitReadsSeed(t)
	call := `SELECT _plan_test_close($1)`
	plantest.WithAndWithoutStatistics(t, pool, func(t *testing.T, way string) {
		first, kept, generic := plantest.ProcedurePlans(t, pool, call, subject).Of(t, "payload ->> 'reason'")
		for _, p := range []struct{ which, plan string }{{"the first call", first}, {"the kept plan", kept}, {"the generic plan", generic}} {
			name := way + ", " + p.which
			t.Logf("%s:\n%s", name, p.plan)
			nodes := nodesOn(p.plan, "message")
			require.NotEmpty(t, nodes, "%s: a read of message", name)
			for _, n := range nodes {
				assert.NotContains(t, n, "Seq Scan", "%s: message scanned: %s", name, n)
				assert.NotContains(t, n, "message_pkey", "%s: every message walked by position: %s", name, n)
				assert.NotContains(t, n, "message_session_idx", "%s: the session's messages read: %s", name, n)
				got := rowsRead(n)
				require.GreaterOrEqual(t, got, 0, "%s: the node's rows: %s", name, n)
				assert.LessOrEqual(t, got, 2, "%s: no more rows than the entry root's terminates: %s", name, n)
			}
		}
	})
}
