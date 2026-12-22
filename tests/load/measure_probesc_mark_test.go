//go:build measure

package load_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// What an "unfinished" mark on the actor row costs a commit
// (docs/tasks.md K-30; the poll's cure B of TestMeasureProbesBPollCure),
// back to back against the product as built, on Postgres and SQLite.
//
// The mark is true when the actor's newest committed step is not final
// (what _unfinished reads): a commit writes it as NOT done, so a one-step
// final turn writes false over false (no change), a turn of three steps
// writes true at the first, true over true at the second and false at the
// final (two flips).
//
// Postgres: a copy of the schema in its own database: the column
// agent.unfinished boolean NOT NULL DEFAULT false, its partial index
// (id) WHERE unfinished, and commit_step as the store defines it with its
// first agent UPDATE also setting unfinished = NOT p_done (the function's
// text edited by the test, in the test's database only).
//
// SQLite: product code cannot be changed, so the copy is the store's own
// file with ALTER TABLE agent ADD COLUMN unfinished, its partial index and
// a TRIGGER AFTER INSERT ON turn_step that sets agent.unfinished from the
// step's final, run inside the store's own CommitStep transaction. That
// is an UPDATE of the agent row the commit already writes, a second
// statement where an inline write would fold into the commit's existing
// UPDATE, so it is a slight upper bound of the inline cost; it is not
// product code.
//
// Cells (each commit of a fresh session, prepared before it is timed,
// median of 50 after 12): "one reply" (a one-step turn), "three steps" (the
// three commits of one turn, summed), "three sends" (one step, three
// replies), "burst 100" (one step, 100 replies). Sizes: quiet (20 sessions)
// and 10,000 actors. MEASURE_RUNS runs a side (3), interleaved built, mark.
// Output lines "MARK ..." are parsed by the report.
//
//	go test -tags measure -run '^TestMeasureProbesCMark$' -count=1 -v -timeout 120m ./tests/load/ > out.txt
func TestMeasureProbesCMark(t *testing.T) {
	runs := measureEnv(t, "MEASURE_RUNS", 3)
	stores := strings.Split(envOr("MEASURE_STORES", "postgres,sqlite"), ",")
	sizes := measureInts(t, "MEASURE_ACTORS", []int{100, 10000})
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	for _, store := range stores {
		for _, n := range sizes {
			for run := 1; run <= runs; run++ {
				for _, variant := range strings.Split(envOr("MEASURE_VARIANTS", "built,mark"), ",") {
					t.Run(fmt.Sprintf("%s/actors=%d/run=%d/%s", store, n, run, variant), func(t *testing.T) {
						markRun(t, url, store, n, run, variant)
					})
				}
			}
		}
	}
}

var markCells = []string{"one reply", "three steps", "three sends", "burst 100"}

func markRun(t *testing.T, url, store string, n, run int, variant string) {
	ctx := context.Background()
	p := &probeB{t: t, calls: 50, name: store, n: n}
	var timed domain.CoordinationStore
	switch store {
	case "postgres":
		p.pool = integtest.NewPool(t, url)
		autovacuumOffEverywhere(t, p.pool)
		if variant == "mark" {
			installPGMark(t, p.pool)
		}
		if variant == "side" {
			installPGSide(t, p.pool)
		}
		s, err := postgres.NewCoordinationStore(ctx, p.pool)
		require.NoError(t, err)
		p.s = s
		p.seed(ctx)
		timed = newHeldStore(t, p.pool).s
	case "sqlite":
		sq := arbortest.OpenSQLite(t, filepath.Join(t.TempDir(), "arbor.db"))
		t.Cleanup(func() { _ = sq.Close() })
		if variant == "mark" {
			installSQLiteMark(t, sq)
		}
		p.s, p.sq = sq, sq
		p.seed(ctx)
		timed = sq
	}
	load := loadAvg()
	for _, cell := range markCells {
		ds := markCell(t, ctx, timed, cell, 62)
		med := median(ds[12:])
		t.Logf("MARK store=%s actors=%d run=%d variant=%s cell=%q median_us=%.1f load=%s", store, n, run, variant, cell, float64(med.Nanoseconds())/1000, load)
	}
}

func installPGMark(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef(p.oid) FROM pg_proc p WHERE p.proname = 'commit_step' AND p.pronamespace = current_schema()::regnamespace`).Scan(&def))
	const from = "projection = coalesce(p_projection, x.projection)\n     WHERE x.id = p_agent;"
	require.Equal(t, 1, strings.Count(def, from), "commit_step's first agent UPDATE")
	def = strings.Replace(def, from, "projection = coalesce(p_projection, x.projection), unfinished = NOT p_done\n     WHERE x.id = p_agent;", 1)
	for _, q := range []string{
		`ALTER TABLE agent ADD COLUMN unfinished boolean NOT NULL DEFAULT false`,
		`CREATE INDEX agent_unfinished_idx ON agent (id) WHERE unfinished`,
		def,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
}

// installPGSide is the other form of the mark: a table of the actors with
// an unfinished turn (one row each, agent_open_turn), written by the
// commit only at the flips (a non-final step inserts it, a final step
// deletes it), and no column or index on agent. commit_step as the store
// defines it, edited in the test's database only: after its turn_step
// INSERT.
func installPGSide(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_functiondef(p.oid) FROM pg_proc p WHERE p.proname = 'commit_step' AND p.pronamespace = current_schema()::regnamespace`).Scan(&def))
	const from = "p_done, p_now, v_added, v_step_pos, coalesce(p_notes, '[]'::jsonb));"
	require.Equal(t, 1, strings.Count(def, from), "commit_step's turn_step INSERT")
	def = strings.Replace(def, from, from+"\n    IF NOT p_done THEN INSERT INTO agent_open_turn (agent_id) VALUES (p_agent) ON CONFLICT DO NOTHING;\n    ELSE DELETE FROM agent_open_turn WHERE agent_id = p_agent; END IF;", 1)
	for _, q := range []string{
		`CREATE TABLE agent_open_turn (agent_id text PRIMARY KEY COLLATE "C")`,
		`ALTER TABLE agent_open_turn SET (autovacuum_enabled = false)`,
		def,
	} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
}

func installSQLiteMark(t *testing.T, s *sqlite.Store) {
	t.Helper()
	for _, q := range []string{
		`ALTER TABLE agent ADD COLUMN unfinished INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX agent_unfinished_idx ON agent (id) WHERE unfinished = 1`,
		`CREATE TRIGGER agent_unfinished_mark AFTER INSERT ON turn_step BEGIN UPDATE agent SET unfinished = (NEW.final = 0) WHERE id = NEW.agent_id; END`,
	} {
		_, err := s.DB().Exec(q)
		require.NoError(t, err, q)
	}
}

var markSeq int

// markCell times calls of cell: each a fresh session made and claimed first.
func markCell(t *testing.T, ctx context.Context, s domain.CoordinationStore, cell string, calls int) []time.Duration {
	var out []time.Duration
	for range calls {
		markSeq++
		id := fmt.Sprintf("mk-%07d", markSeq)
		root := id + "-root"
		at := probeT0
		ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(30 * 24 * time.Hour), CreatedAt: at}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
			[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		c, ok, err := s.ClaimAgent(ctx, root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		reply := func(i int) domain.Send {
			return domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s %d %s"}`, id, i, strings.Repeat("x", 40)))}
		}
		step := func(n int, done bool, sends ...domain.Send) domain.StepCommit {
			st := domain.Step{Recorded: []byte(`[]`), State: []byte(fmt.Sprintf(`{"n":%d}`, n)), Send: sends, Done: done}
			if n == 1 {
				st.Status = domain.AgentRunning
				for _, m := range c.Due {
					st.Consumed = append(st.Consumed, m.Seq)
				}
			}
			return domain.StepCommit{AgentID: root, Epoch: c.Agent.Epoch, Step: n, Node: "n", Out: st}
		}
		var cmds []domain.StepCommit
		switch cell {
		case "one reply":
			cmds = []domain.StepCommit{step(1, true, reply(0))}
		case "three steps":
			cmds = []domain.StepCommit{step(1, false), step(2, false), step(3, true, reply(0))}
		case "three sends":
			cmds = []domain.StepCommit{step(1, true, reply(0), reply(1), reply(2))}
		case "burst 100":
			var sends []domain.Send
			for i := range 100 {
				sends = append(sends, reply(i))
			}
			cmds = []domain.StepCommit{step(1, true, sends...)}
		}
		began := time.Now()
		for _, cmd := range cmds {
			require.NoError(t, s.CommitStep(ctx, cmd, at))
		}
		out = append(out, time.Since(began))
		require.NoError(t, s.ReleaseLease(ctx, root, c.Agent.Epoch))
	}
	return out
}

// TestMeasureProbesCHot is whether the actor row's update stays in place
// (heap-only, HOT) on Postgres, as built and with the mark and its partial
// index: pg_stat_user_tables n_tup_upd and n_tup_hot_upd for agent over
// the claims, the commits and the lease releases of 1,000 sessions (one
// root each, made before the window) on a database of MEASURE_ACTORS
// (10,000) actors written through the store, autovacuum off on every
// table, the counters flushed (pg_stat_force_next_flush on the held
// connection that made the calls); and the pages of agent and each of its
// indexes before and after the commits. Two shapes: "one-step turns" (1,000
// commits, each final) and "three-step turns" (334 turns of three commits).
// The mark's share of flips: one-step turns write false over false, a
// three-step turn flips it twice (set at its first step, cleared at its
// final one), so no commit of the first shape and two of every three of
// the second change it (the second step writes true over true).
//
//	go test -tags measure -run '^TestMeasureProbesCHot$' -count=1 -v -timeout 60m ./tests/load/ > out.txt
func TestMeasureProbesCHot(t *testing.T) {
	n := measureEnv(t, "MEASURE_ACTORS", 10000)
	url, stop, err := integtest.StartPostgres()
	require.NoError(t, err)
	t.Cleanup(stop)
	for _, shape := range []string{"one-step turns", "three-step turns"} {
		for _, variant := range strings.Split(envOr("MEASURE_VARIANTS", "built,mark"), ",") {
			t.Run(shape+"/"+variant, func(t *testing.T) { hotRun(t, url, n, shape, variant) })
		}
	}
}

func hotRun(t *testing.T, url string, n int, shape, variant string) {
	ctx := context.Background()
	p := &probeB{t: t, calls: 50, name: "postgres", n: n}
	p.pool = integtest.NewPool(t, url)
	autovacuumOffEverywhere(t, p.pool)
	if variant == "mark" {
		installPGMark(t, p.pool)
	}
	if variant == "side" {
		installPGSide(t, p.pool)
	}
	s, err := postgres.NewCoordinationStore(ctx, p.pool)
	require.NoError(t, err)
	p.s = s
	p.seed(ctx)
	h := newHeldStore(t, p.pool)
	type sess struct {
		root string
		c    domain.Claim
	}
	turns, steps := 1000, 1
	if shape == "three-step turns" {
		turns, steps = 334, 3
	}
	var ss []sess
	at := probeT0
	for i := range turns {
		id := fmt.Sprintf("hot-%05d", i)
		root := id + "-root"
		ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
			Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(30 * 24 * time.Hour), CreatedAt: at}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag},
			[]domain.Message{{ID: id + "-boot", SessionID: id, ToAgent: root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil))
		ss = append(ss, sess{root: root})
	}
	snap := func() (upd, hot int64) {
		_, err := h.pool.Exec(ctx, `SELECT pg_stat_force_next_flush()`)
		require.NoError(t, err)
		_, err = h.pool.Exec(ctx, `SELECT 1`)
		require.NoError(t, err)
		require.NoError(t, h.pool.QueryRow(ctx, `SELECT n_tup_upd, n_tup_hot_upd FROM pg_stat_user_tables WHERE relname = 'agent'`).Scan(&upd, &hot))
		return
	}
	pages := func() string {
		rows, err := h.pool.Query(ctx, `SELECT c.relname, pg_relation_size(c.oid) / 8192 FROM pg_class c
			WHERE c.oid = 'agent'::regclass OR c.oid IN (SELECT indexrelid FROM pg_index WHERE indrelid = 'agent'::regclass) ORDER BY 1`)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var name string
			var pg int64
			require.NoError(t, rows.Scan(&name, &pg))
			out = append(out, fmt.Sprintf("%s %d", name, pg))
		}
		return strings.Join(out, ", ")
	}
	u0, h0 := snap()
	p0 := pages()
	for i := range ss {
		c, ok, err := h.s.ClaimAgent(ctx, ss[i].root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		ss[i].c = c
	}
	u1, h1 := snap()
	for i, x := range ss {
		for k := 1; k <= steps; k++ {
			st := domain.Step{Recorded: []byte(`[]`), State: []byte(fmt.Sprintf(`{"n":%d}`, k)), Done: k == steps}
			if k == 1 {
				st.Status = domain.AgentRunning
				for _, m := range x.c.Due {
					st.Consumed = append(st.Consumed, m.Seq)
				}
			}
			if k == steps {
				st.Send = []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%d"}`, i))}}
			}
			require.NoError(t, h.s.CommitStep(ctx, domain.StepCommit{AgentID: x.root, Epoch: x.c.Agent.Epoch, Step: k, Node: "n", Out: st}, at))
			if variant == "side" && k == 1 && i == 0 && steps > 1 {
				var c int
				require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM agent_open_turn WHERE agent_id = $1`, x.root).Scan(&c))
				require.Equal(t, 1, c, "the side table's row is written by a non-final step")
			}
			if variant == "mark" && k == 1 && i == 0 && steps > 1 {
				var flag bool
				require.NoError(t, h.pool.QueryRow(ctx, `SELECT unfinished FROM agent WHERE id = $1`, x.root).Scan(&flag))
				require.True(t, flag, "the mark is set by a non-final step")
			}
		}
		if variant == "side" && i == 0 {
			var c int
			require.NoError(t, h.pool.QueryRow(ctx, `SELECT count(*) FROM agent_open_turn WHERE agent_id = $1`, x.root).Scan(&c))
			require.Zero(t, c, "the side table's row is deleted by the final step")
		}
		if variant == "mark" && i == 0 {
			var flag bool
			require.NoError(t, h.pool.QueryRow(ctx, `SELECT unfinished FROM agent WHERE id = $1`, x.root).Scan(&flag))
			require.False(t, flag, "the mark is clear after the final step")
		}
	}
	u2, h2 := snap()
	p2 := pages()
	for _, x := range ss {
		require.NoError(t, h.s.ReleaseLease(ctx, x.root, x.c.Agent.Epoch))
	}
	u3, h3 := snap()
	if variant == "side" {
		var side int64
		require.NoError(t, h.pool.QueryRow(ctx, `SELECT pg_relation_size('agent_open_turn') / 8192 + pg_relation_size('agent_open_turn_pkey') / 8192`).Scan(&side))
		p2 += fmt.Sprintf(", agent_open_turn + its key %d", side)
	}
	t.Logf("HOT shape=%q variant=%s actors=%d: claims (%d) agent updates %d, HOT %d; commits (%d) updates %d, HOT %d; releases updates %d, HOT %d; agent pages and indexes before the commits: %s; after: %s",
		shape, variant, n, len(ss), u1-u0, h1-h0, len(ss)*steps, u2-u1, h2-h1, u3-u2, h3-h2, p0, p2)
}
