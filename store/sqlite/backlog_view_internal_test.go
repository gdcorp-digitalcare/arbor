package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
)

// The sweeper's statement reads outbox_read's rows through the view's own
// definition with the index named (outboxReadSelect, outboxReadJoins,
// INDEXED BY outbox_unpumped_pos_idx), where every other read names the
// view: one definition, but it can still be used wrongly. For the same
// query the sweeper's statement returns, row for row and every column,
// what the same statement over the view returns, on a database with a
// fork's copied rows (read re-keyed: rekey is the fork's ids at or before
// its fork_end; made undelivered below), rows after the fork, a payload blob two rows share, a
// session with two exposed roots, a root no stream carries, rows for no
// one, rows delivered and not, rows younger than an age bound; with and
// without an age bound and a limit, paged on after the last position (a
// stream is chosen in Go, after the statement).
func TestTheSweepersStatementReadsWhatTheViewReads(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	t0 := coordtest.T0()
	exposed := map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}
	session := func(id string, roots ...domain.Agent) {
		var boots []domain.Message
		for i := range roots {
			roots[i].SessionID, roots[i].Status, roots[i].State = id, domain.AgentInitializing, []byte(`{}`)
			roots[i].DefinitionURN, roots[i].MaxLifetimeAt, roots[i].CreatedAt = "seed:"+roots[i].ID+":1", t0.Add(24*time.Hour), t0
			boots = append(boots, domain.Message{ID: roots[i].ID + "-boot", SessionID: id, ToAgent: roots[i].ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0})
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: roots[0].ID, Status: domain.SessionRunning, CreatedAt: t0,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, roots, boots, nil))
	}
	commit := func(agent string, at time.Time, sends ...domain.Send) {
		c, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok, "claim %s", agent)
		st := domain.Step{Recorded: []byte(`[]`), Send: sends, Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		require.NoError(t, s.ReleaseLease(ctx, agent, c.Agent.Epoch))
	}
	out := func(agent string, n int) domain.Send { // a body naming its agent, so a fork's copy reads re-keyed
		return domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"from":%q,"n":%d}`, agent, n))}
	}
	shared := domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"the same body twice"}`)}
	none := domain.Send{To: domain.ToOutside, Type: "secret", Body: []byte(`{}`), For: domain.ForNone}

	session("v-o", domain.Agent{ID: "v-o-one", Modules: exposed}, domain.Agent{ID: "v-o-two", Modules: exposed})
	session("v-u", domain.Agent{ID: "v-u-root"}) // a root no stream carries
	for i := 1; i <= 4; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		commit("v-o-one", at, out("v-o-one", i), none)
		commit("v-o-two", at, out("v-o-two", i), shared)
		commit("v-u-root", at, out("v-u-root", i))
	}
	rows, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: "v-o"})
	require.NoError(t, err)
	require.NoError(t, s.MarkDelivered(ctx, rows[0].Binding, rows[0].Pos, t0)) // one delivered
	ledger, err := s.LedgerSince(ctx, "v-o", 0, 0)
	require.NoError(t, err)
	at := ledger[len(ledger)-1].Pos
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: "v-o", At: at, NewID: "v-f", By: "u",
		AgentIDs: map[string]string{"v-o-one": "v-f-one", "v-o-two": "v-f-two"}, BindingIDs: map[string]string{}}, t0.Add(10*time.Minute))
	require.NoError(t, err)
	// A fork copies its origin's rows as delivered (history, not
	// deliveries: domain's fork plan), so no backlog read meets a copy. To
	// read the view's rekey through both statements, the copies are made
	// undelivered here, on the test's own database: a shape the store does
	// not write, for the definitions' sake.
	res, err := s.DB().Exec(`UPDATE outbox_event SET pumped_at = NULL WHERE agent_id IN ('v-f-one', 'v-f-two')`)
	require.NoError(t, err)
	copies, err := res.RowsAffected()
	require.NoError(t, err)
	require.Positive(t, copies, "the fork copied its origin's rows")
	commit("v-f-one", t0.Add(11*time.Minute), out("v-f-one", 5), shared) // after the fork's end: read as written
	commit("v-o-one", t0.Add(2*time.Hour), out("v-o-one", 6))            // younger than the age bound below

	viewOf := func(q string) string {
		named := `(` + outboxReadSelect + ` INDEXED BY outbox_unpumped_pos_idx` + outboxReadJoins + `)`
		require.Equal(t, 1, strings.Count(q, named), "the sweeper's statement reads the view's definition with the index named:\n%s", q)
		return strings.Replace(q, named, `outbox_read`, 1)
	}
	read := func(q string, args ...any) [][]any {
		rs, err := s.DB().Query(q, args...)
		require.NoError(t, err)
		defer rs.Close()
		cols, err := rs.Columns()
		require.NoError(t, err)
		var out [][]any
		for rs.Next() {
			v := make([]any, len(cols))
			p := make([]any, len(cols))
			for i := range v {
				p[i] = &v[i]
			}
			require.NoError(t, rs.Scan(p...))
			out = append(out, v)
		}
		require.NoError(t, rs.Err())
		return out
	}
	rekeyed := 0
	for _, older := range []time.Time{{}, t0.Add(time.Hour)} {
		for _, limit := range []int{0, 1, 2, 3, 500} {
			after := int64(0)
			for page := 0; page < 100; page++ {
				q, args := streamBacklogQuery(domain.StreamQuery{OlderThan: older, Limit: limit}, after)
				got := read(q, args...)
				want := read(viewOf(q), args...)
				require.Equal(t, want, got, "age %v, limit %d, page %d: the sweeper's statement reads what the view reads", !older.IsZero(), limit, page)
				for _, r := range got {
					if r[8] != nil {
						rekeyed++
					}
				}
				if limit == 0 || len(got) < limit {
					break
				}
				after = got[len(got)-1][0].(int64)
			}
		}
	}
	require.Positive(t, rekeyed, "a fork's copied rows were read, with their rekey")
}
