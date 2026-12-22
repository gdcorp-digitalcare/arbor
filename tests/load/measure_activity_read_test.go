//go:build measure

package load_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// What a claim pays to read its actor's activity (domain.ReadActivity, the
// runtime's read at a turn's start, activity_note.go): an idle actor's (its
// newest step's note says its activity is over: one page of its own ledger)
// and an actor whose activity has been open for the whole session (it spawned
// a reporting child that never reports, so the read rebuilds the activity
// from its first step: the worst case). Each session holds MEASURE_ROWS ledger
// rows (default 100,000) of its root's turns (a message, its consumption, the
// step, a reply and an event), its notes stamped as the runtime stamps them.
// Medians of MEASURE_CALLS (default 30), on memory, SQLite and Postgres.
//
//	go test -tags measure -run '^TestMeasureActivityReadAtAClaim$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureActivityReadAtAClaim(t *testing.T) {
	rows := measureEnv(t, "MEASURE_ROWS", 100000)
	calls := measureEnv(t, "MEASURE_CALLS", 30)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	stores := []struct {
		name string
		open func() domain.CoordinationStore
	}{
		{"memory", func() domain.CoordinationStore { return memory.NewCoordinationStore() }},
		{"sqlite", func() domain.CoordinationStore {
			return arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "activity.db"))
		}},
		{"postgres", func() domain.CoordinationStore {
			pool := ledgerDB(t, url, fmt.Sprintf("activity_%d_%d", os.Getpid(), time.Now().UnixNano()), "")
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			return s
		}},
	}
	fmt.Printf("MEASURE activity read | store | session | ledger rows | ReadActivity median | best |\n")
	for _, st := range stores {
		for _, open := range []bool{false, true} {
			s := st.open()
			sid := fmt.Sprintf("act-%v", open)
			root, n := seedActivityTurns(t, s, sid, open, max(1, rows/5))
			median := func() (time.Duration, time.Duration) {
				var ds []time.Duration
				for range calls {
					t0 := time.Now()
					a, err := domain.ReadActivity(ctx, s, sid, root)
					ds = append(ds, time.Since(t0))
					require.NoError(t, err)
					require.Equal(t, open, a.Open(), "the activity's state as seeded")
				}
				slices.Sort(ds)
				return ds[len(ds)/2], ds[0]
			}
			med, best := median()
			label := "idle"
			if open {
				label = "open the whole session"
			}
			fmt.Printf("MEASURE activity read | %s | %s | %d | %s | %s |\n", st.name, label, n, med, best)
		}
	}
}

// seedActivityTurns writes a session of one root through turns turns, each a
// message, its consumption, the step, a reply and an event, every step's
// activity note stamped as the runtime's (domain.ActivityState.ApplyCommit,
// kept here between commits as a resident keeps it). With open, the root's
// first step spawns a child that reports and never does, so its activity is
// open for the whole session. It answers the root's id and the ledger's rows.
func seedActivityTurns(t *testing.T, s domain.CoordinationStore, sid string, open bool, turns int) (string, int) {
	root, n, _ := seedActivityTurnsTimed(t, s, sid, open, true, turns)
	return root, n
}

// seedActivityTurnsTimed is seedActivityTurns with each CommitStep timed, and
// with stamped false the steps carry no activity note (the commit's cost
// before the note).
func seedActivityTurnsTimed(t *testing.T, s domain.CoordinationStore, sid string, open, stamped bool, turns int) (string, int, []time.Duration) {
	t.Helper()
	ctx := context.Background()
	at := coordtest.T0()
	const node, ttl = "act-node", 24 * time.Hour
	root := sid + "-root"
	require.NoError(t, s.CreateSession(ctx, domain.Session{ID: sid, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}},
		[]domain.Agent{{ID: root, SessionID: sid, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: at.Add(ttl), CreatedAt: at}},
		[]domain.Message{{ID: root + "-boot", SessionID: sid, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
	st := &domain.ActivityState{}
	var took []time.Duration
	for turn := range turns {
		if turn > 0 {
			_, _, err := s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-m%d", root, turn), SessionID: sid, ToAgent: root, Kind: domain.KindUserMsg,
				Payload: []byte(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}, at)
			require.NoError(t, err)
		}
		c, ok, err := s.ClaimAgent(ctx, root, node, ttl, at)
		require.NoError(t, err)
		require.True(t, ok)
		step := domain.Step{Recorded: []byte(`[{"type":"message","role":"assistant","content":"hi"}]`), State: []byte(`{}`), Done: true,
			Send: []domain.Send{
				domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(`{}`)}),
				{To: domain.ToOutside, Type: "reply", Body: []byte(`{"text":"a reply"}`)},
			}}
		if open && turn == 0 {
			child := domain.Agent{ID: root + "-child", SessionID: sid, ParentID: root, DefinitionURN: "seed:worker:1", Status: domain.AgentInitializing,
				State: []byte(`{}`), MaxLifetimeAt: at.Add(ttl), CreatedAt: at}
			step.Send = append(step.Send, domain.SpawnSend(child, domain.Message{ID: child.ID + "-boot", SessionID: sid, ToAgent: child.ID, FromAgent: root,
				Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}))
		}
		for _, m := range c.Due {
			step.Consumed = append(step.Consumed, m.Seq)
		}
		if c.Agent.Status == domain.AgentInitializing {
			step.Status = domain.AgentRunning
		}
		commit := domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: step}
		t0 := time.Now()
		if stamped {
			st.ApplyCommit(root, commit, domain.ActivityCommit{})
			commit.Out.Notes = append(commit.Out.Notes, domain.ActivityNoteOf(st))
		}
		require.NoError(t, s.CommitStep(ctx, commit, at))
		took = append(took, time.Since(t0))
	}
	all, err := s.LedgerSince(ctx, sid, 0, 0)
	require.NoError(t, err)
	return root, len(all), took
}

// What carrying the note costs a commit: CommitStep p50 and p95 with the
// step's activity note computed and written, and without it, on each store,
// MEASURE_TURNS turns of an idle root (default 4,000), the two alternated
// MEASURE_REPS times (default 3).
//
//	go test -tags measure -run '^TestMeasureActivityNoteCommitCost$' -count=1 -v -timeout 60m ./tests/load/
func TestMeasureActivityNoteCommitCost(t *testing.T) {
	turns := measureEnv(t, "MEASURE_TURNS", 4000)
	reps := measureEnv(t, "MEASURE_REPS", 3)
	ctx := context.Background()
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	open := map[string]func(i int) domain.CoordinationStore{
		"memory": func(int) domain.CoordinationStore { return memory.NewCoordinationStore() },
		"sqlite": func(i int) domain.CoordinationStore {
			return arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), fmt.Sprintf("cost-%d.db", i)))
		},
		"postgres": func(i int) domain.CoordinationStore {
			pool := ledgerDB(t, url, fmt.Sprintf("notecost_%d_%d", os.Getpid(), i), "")
			s, err := postgres.NewCoordinationStore(ctx, pool)
			require.NoError(t, err)
			return s
		},
	}
	fmt.Printf("MEASURE note commit | store | arm | commits | CommitStep p50 | p95 |\n")
	i := 0
	for _, name := range []string{"memory", "sqlite", "postgres"} {
		var with, without []time.Duration
		for range reps {
			for _, stamped := range []bool{false, true} {
				i++
				_, _, took := seedActivityTurnsTimed(t, open[name](i), fmt.Sprintf("cost-%d", i), false, stamped, turns)
				if stamped {
					with = append(with, took...)
				} else {
					without = append(without, took...)
				}
			}
		}
		pct := func(ds []time.Duration, p int) time.Duration {
			s := slices.Clone(ds)
			slices.Sort(s)
			return s[min(len(s)-1, len(s)*p/100)]
		}
		fmt.Printf("MEASURE note commit | %s | without | %d | %s | %s |\n", name, len(without), pct(without, 50), pct(without, 95))
		fmt.Printf("MEASURE note commit | %s | with | %d | %s | %s |\n", name, len(with), pct(with, 50), pct(with, 95))
	}
}
