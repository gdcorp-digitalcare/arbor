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

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// TestMeasureInsertAndCommitWithASend measures InsertMessage and CommitStep
// with one send to a child (the claim, the post that gives the step
// something to consume and the release around it not timed), the median of
// 200 calls each, and the load average around them. A store change that
// touches how a time reaches the procedures is measured with it
// (the notice-resolution cure, 2026-11-16). Reproduce with:
//
//	go test -p 1 -tags 'integration measure' -run '^TestMeasureInsertAndCommitWithASend$' -count=1 -v -timeout 20m ./store/postgres/
func TestMeasureInsertAndCommitWithASend(t *testing.T) {
	const reps = 200
	ctx := context.Background()
	pool := newPlanPool(t)
	sd := newSeeder(t, pool)
	c := newChat("m0", false)
	require.NoError(t, sd.open(ctx, c))
	load := func() string {
		out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
		if err != nil {
			return err.Error()
		}
		return strings.TrimSpace(string(out))
	}
	// a node's watch is open and read while the calls are timed, so the
	// notice's path is measured with its watcher (K-57)
	wctx, stop := context.WithCancel(ctx)
	defer stop()
	watch, err := sd.s.WatchWork(wctx)
	require.NoError(t, err)
	go func() {
		for range watch {
		}
	}()
	before := load()
	// a clock with nanoseconds (MEASURE_NS, default 777; 0 for whole microseconds)
	ns := 777
	if v := os.Getenv("MEASURE_NS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		ns = n
	}
	at := seedTime().Add(10 * time.Hour).Add(time.Duration(ns) * time.Nanosecond)
	var inserts, commits []time.Duration
	for i := range reps {
		m := domain.Message{ID: fmt.Sprintf("m0-meas-%d", i), SessionID: c.id, ToAgent: c.root, Kind: domain.KindUserMsg,
			Payload: []byte(`{"text":"x"}`), DeliverAt: at, CreatedAt: at}
		start := time.Now()
		_, _, err := sd.s.InsertMessage(ctx, m, at)
		inserts = append(inserts, time.Since(start))
		require.NoError(t, err)
		cl, ok, err := sd.s.ClaimAgent(ctx, c.root, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		start = time.Now()
		err = sd.s.CommitStep(ctx, domain.StepCommit{AgentID: c.root, Epoch: cl.Agent.Epoch, Step: 1, Node: "n",
			Out: domain.Step{Recorded: []byte(`[]`), Consumed: seqsOf(cl.Due), Done: true,
				Send: []domain.Send{{To: domain.Address(c.children[0]), Type: string(domain.KindPeerMsg), Body: []byte(`{}`)}}}}, at)
		commits = append(commits, time.Since(start))
		require.NoError(t, err)
		require.NoError(t, sd.s.ReleaseLease(ctx, c.root, cl.Agent.Epoch))
	}
	med := func(d []time.Duration) time.Duration {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)/2]
	}
	t.Logf("MEASURE InsertMessage median %v, CommitStep with one send median %v, over %d calls each; load before %s, after %s",
		med(inserts), med(commits), reps, before, load())
}

func seqsOf(ms []domain.Message) []int64 {
	out := make([]int64, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}
