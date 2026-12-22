//go:build integration && measure

package postgres_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// TestMeasureACommitsConsumption measures a commit consuming 1, 3 and 50
// messages, and one withdrawing 1 and 5 timers it set just before, through the store's CommitStep as a node calls it (the claim and
// the release around it not timed), commit_step as remade against main's
// (consumableAsBuilt, two copies in schemas of the test's own, so the
// spread of the same procedure is beside the difference), the three
// connections' commits interleaved, MEASURE_CONSUME_REPS (default 50)
// rounds, the median of each: young to grown (the connections planned in
// the young database analyzed at 4 pages of message, 11 commits each,
// then grown to 100,000 messages, the statistics left), quiet (a database
// grown to 100,000 messages and analyzed, 20 commits each first) and an
// outage of other sessions (the quiet connections kept, then 50,000 rows
// not yet delivered written across 500 other sessions, no ANALYZE). Each
// commit consumes messages posted to its subject just before it (not
// timed), the newest rows of message. Reproduce with:
//
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureACommitsConsumption$' -count=1 -v -timeout 120m ./store/postgres/
func TestMeasureACommitsConsumption(t *testing.T) {
	runConsumeMeasure(t, []consumeMeasureCand{{"as built (1)", "consume_built_1", consumableAsBuilt("consume_built_1")}, {"remade", "", nil},
		{"as built (2)", "consume_built_2", consumableAsBuilt("consume_built_2")}}, true)
}

// consumeMeasureCand is one procedure measured: a copy in schema made by
// install, or the store's ("" and nil).
type consumeMeasureCand struct {
	name, schema string
	install      func(t *testing.T, pool *pgxpool.Pool)
}

// runConsumeMeasure is the measure (TestMeasureACommitsConsumption's doc)
// of cands, young to grown only if young.
func runConsumeMeasure(t *testing.T, cands []consumeMeasureCand, young bool) {
	reps := 50
	if v := os.Getenv("MEASURE_CONSUME_REPS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		reps = n
	}
	ctx := context.Background()
	load := func() string {
		out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
		if err != nil {
			return err.Error()
		}
		return strings.TrimSpace(string(out))
	}
	var b strings.Builder
	var names []string
	for _, c := range cands {
		names = append(names, c.name)
	}
	b.WriteString("| Shape | Consumed | " + strings.Join(names, " ms | ") + " ms | rows of message the check read: " + strings.Join(names, " / ") + " | load before / after |\n|---|---|" +
		strings.Repeat("---|", len(cands)) + "---|---|\n")
	type rig struct {
		db   *consumeDB
		subs []*consumeSubject
		hs   []*held
	}
	setup := func(t *testing.T, young bool) *rig {
		r := &rig{db: newConsumeDB(t)}
		for _, c := range cands {
			if c.install != nil {
				c.install(t, r.db.pool)
			}
		}
		if young {
			y0 := r.db.young(t)
			r.db.youngTo(t, y0, 4)
		}
		for i := range cands {
			s := &consumeSubject{c: newChat(fmt.Sprintf("s%d", i), false)}
			require.NoError(t, r.db.sd.open(ctx, s.c))
			r.subs = append(r.subs, s)
		}
		return r
	}
	conns := func(t *testing.T, r *rig) {
		for _, c := range cands {
			var sets []string
			if c.schema != "" {
				sets = []string{`SET search_path = ` + c.schema + `, public`}
			}
			r.hs = append(r.hs, probeConn(t, r.db.pool, sets...))
		}
	}
	// commit is one measured commit on h of sub's root consuming n messages
	// posted just before (not timed), its time
	commit := func(t *testing.T, r *rig, h *held, sub *consumeSubject, n int) float64 {
		at := seedTime()
		var seqs []int64
		for i := range n {
			sub.round++
			seq, _, err := r.db.sd.s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-m-%d-%d", sub.c.id, sub.round, i), SessionID: sub.c.id, ToAgent: sub.c.root,
				Kind: domain.KindUserMsg, Payload: []byte(fmt.Sprintf(`{"text":"%s"}`, filler(fmt.Sprintf("%s/m/%d/%d", sub.c.id, sub.round, i)))), DeliverAt: at, CreatedAt: at}, at)
			require.NoError(t, err)
			seqs = append(seqs, seq)
		}
		cl, ok, err := h.s.ClaimAgent(ctx, sub.c.root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[{"measure":1}]`), State: []byte(`{}`), Consumed: seqs, Done: true,
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s"}`, filler(fmt.Sprintf("%s/r/%d", sub.c.id, sub.round))))}}}
		if cl.Agent.Status == domain.AgentInitializing {
			st.Status = domain.AgentRunning
		}
		began := time.Now()
		require.NoError(t, h.s.CommitStep(ctx, domain.StepCommit{AgentID: sub.c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		d := float64(time.Since(began).Microseconds()) / 1000
		require.NoError(t, h.s.ReleaseLease(ctx, sub.c.root, cl.Agent.Epoch))
		return d
	}
	// withdraw is one measured commit on h of sub's root withdrawing k
	// timers it set just before (not timed), its time
	withdraw := func(t *testing.T, r *rig, h *held, sub *consumeSubject, k int) float64 {
		at := seedTime()
		set, ok, err := r.db.sd.s.ClaimAgent(ctx, sub.c.root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		var ids []string
		var sends []domain.Send
		for i := range k {
			sub.round++
			id := fmt.Sprintf("%s-w-%d-%d", sub.c.id, sub.round, i)
			ids = append(ids, id)
			sends = append(sends, domain.Send{To: domain.Address(sub.c.root), Type: string(domain.KindWake), Body: []byte(`{}`), At: at.Add(24 * time.Hour), ID: id})
		}
		require.NoError(t, r.db.sd.s.CommitStep(ctx, domain.StepCommit{AgentID: sub.c.root, Epoch: set.Agent.Epoch, Step: 1, Node: "n",
			Out: domain.Step{Recorded: []byte(`[]`), State: []byte(`{}`), Send: sends, Done: true}}, at))
		require.NoError(t, r.db.sd.s.ReleaseLease(ctx, sub.c.root, set.Agent.Epoch))
		cl, ok, err := h.s.ClaimAgent(ctx, sub.c.root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: []byte(`[{"measure":1}]`), State: []byte(`{}`), Withdraw: ids, Done: true,
			Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"%s"}`, filler(fmt.Sprintf("%s/w/%d", sub.c.id, sub.round))))}}}
		began := time.Now()
		require.NoError(t, h.s.CommitStep(ctx, domain.StepCommit{AgentID: sub.c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: st}, at))
		d := float64(time.Since(began).Microseconds()) / 1000
		require.NoError(t, h.s.ReleaseLease(ctx, sub.c.root, cl.Agent.Epoch))
		return d
	}
	// rows is the rows of message the check read in one more commit of n
	// on h (rolled back, the subject given n due messages first)
	rows := func(t *testing.T, r *rig, h *held, sub *consumeSubject, n int) string {
		r.db.refresh(t, sub, n)
		got := consumeReads(t, h, func() error { return consumeCommit(h, sub, n) })
		return fmtN(got[consumeStatements[0].name].total())
	}
	warm := func(t *testing.T, r *rig, calls int) {
		for range calls {
			for i, h := range r.hs {
				commit(t, r, h, r.subs[i], 1)
			}
		}
	}
	record := func(t *testing.T, shape string, r *rig) {
		for _, n := range []int{1, 3, 50} {
			before := load()
			ds := make([][]float64, len(cands))
			for range reps {
				for i, h := range r.hs {
					ds[i] = append(ds[i], commit(t, r, h, r.subs[i], n))
				}
			}
			row := fmt.Sprintf("| %s | %d |", shape, n)
			var read []string
			for i, h := range r.hs {
				sort.Float64s(ds[i])
				row += fmt.Sprintf(" %.3f |", ds[i][len(ds[i])/2])
				read = append(read, rows(t, r, h, r.subs[i], n))
			}
			b.WriteString(row + " " + strings.Join(read, " / ") + " | " + before + " / " + load() + " |\n")
		}
		for _, k := range []int{1, 5} {
			before := load()
			ds := make([][]float64, len(cands))
			for range reps {
				for i, h := range r.hs {
					ds[i] = append(ds[i], withdraw(t, r, h, r.subs[i], k))
				}
			}
			row := fmt.Sprintf("| %s | withdraw %d |", shape, k)
			for i := range r.hs {
				sort.Float64s(ds[i])
				row += fmt.Sprintf(" %.3f |", ds[i][len(ds[i])/2])
			}
			b.WriteString(row + " | " + before + " / " + load() + " |\n")
		}
		t.Logf("CONSUME MEASURE so far:\n%s", b.String())
	}
	t.Run("young to grown", func(t *testing.T) {
		if !young {
			t.Skip("not asked")
		}
		r := setup(t, true)
		_, err := r.db.pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, r.db.pool)
		t.Logf("young: %s", sizes(t, r.db.pool))
		conns(t, r)
		warm(t, r, keptCalls)
		r.db.growTo(t, 100_000, 0, nil)
		analyzedByTheTest(t, r.db.pool)
		t.Logf("grown: %s", sizes(t, r.db.pool))
		record(t, "young to grown", r)
	})
	t.Run("quiet, then an outage", func(t *testing.T) {
		r := setup(t, false)
		r.db.growTo(t, 100_000, 0, nil)
		_, err := r.db.pool.Exec(ctx, `ANALYZE`)
		require.NoError(t, err)
		analyzedByTheTest(t, r.db.pool)
		t.Logf("quiet: %s", sizes(t, r.db.pool))
		conns(t, r)
		warm(t, r, 20)
		record(t, "quiet", r)
		for _, c := range r.db.chats[:500] {
			var sends []domain.Send
			for k := range 100 {
				sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: []byte(fmt.Sprintf(`{"text":"outage %s %d %s"}`, c.id, k, filler(c.id+fmt.Sprint(k))))})
			}
			require.NoError(t, r.db.sd.commit(ctx, c.root, 1000, sends...))
		}
		analyzedByTheTest(t, r.db.pool)
		var undelivered int
		require.NoError(t, r.db.pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE pumped_at IS NULL`).Scan(&undelivered))
		t.Logf("the outage: %d rows not yet delivered; %s", undelivered, sizes(t, r.db.pool))
		record(t, "outage of other sessions", r)
	})
	t.Logf("MEASURE a commit's consumption:\n%s", b.String())
}
