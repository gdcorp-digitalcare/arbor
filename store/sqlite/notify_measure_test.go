//go:build measure

package sqlite_test

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/store/sqlite"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// TestMeasureInsertAndCommitWithASend measures InsertMessage and CommitStep
// with one send to a child (the claim, the post that gives the step
// something to consume and the release around it not timed), the median of
// 200 calls each, and the load average around them (K-57: the notice's path
// is on both). Reproduce with:
//
//	go test -tags measure -run '^TestMeasureInsertAndCommitWithASend$' -count=1 -v -timeout 20m ./store/sqlite/
func TestMeasureInsertAndCommitWithASend(t *testing.T) {
	const reps = 200
	ctx := context.Background()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	defer s.Close()
	t0 := time.Date(2026, 9, 13, 12, 0, 0, 777, time.UTC)
	ses := domain.Session{ID: "care.m0", Definition: domain.Definition{App: "care", Release: "1.0.0", Params: []byte(`{}`)}, Status: domain.SessionRunning, CreatedAt: t0}
	root := domain.Agent{ID: "care.m0-root", SessionID: ses.ID, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: t0.Add(time.Hour * 100), CreatedAt: t0}
	boot := domain.Message{ID: "care.m0-boot", SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: t0, CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	seqs := func(ms []domain.Message) []int64 {
		var out []int64
		for _, m := range ms {
			out = append(out, m.Seq)
		}
		return out
	}
	c, ok, err := s.ClaimAgent(ctx, root.ID, "n", time.Hour, t0)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: "care.m0-child", DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing, State: []byte(`{}`), MaxLifetimeAt: t0.Add(100 * time.Hour), CreatedAt: t0}
	sp := domain.SpawnSend(child, domain.Message{ID: "care.m0-cboot", Kind: domain.KindBoot, Payload: []byte(`{"task":"x"}`), DeliverAt: t0})
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: []byte(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sp}}}, t0))
	require.NoError(t, s.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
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
	watch, err := s.WatchWork(wctx)
	require.NoError(t, err)
	go func() {
		for range watch {
		}
	}()
	before := load()
	at := t0.Add(10 * time.Hour)
	var inserts, commits []time.Duration
	for i := range reps {
		m := domain.Message{ID: fmt.Sprintf("m0-meas-%d", i), SessionID: ses.ID, ToAgent: root.ID, Kind: domain.KindUserMsg,
			Payload: []byte(`{"text":"x"}`), DeliverAt: at, CreatedAt: at}
		start := time.Now()
		_, _, err := s.InsertMessage(ctx, m, at)
		inserts = append(inserts, time.Since(start))
		require.NoError(t, err)
		cl, ok, err := s.ClaimAgent(ctx, root.ID, "n", time.Hour, at)
		require.NoError(t, err)
		require.True(t, ok)
		start = time.Now()
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: cl.Agent.Epoch, Step: 1, Node: "n",
			Out: domain.Step{Recorded: []byte(`[]`), Consumed: seqs(cl.Due), Done: true,
				Send: []domain.Send{{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg), Body: []byte(`{}`)}}}}, at)
		commits = append(commits, time.Since(start))
		require.NoError(t, err)
		require.NoError(t, s.ReleaseLease(ctx, root.ID, cl.Agent.Epoch))
	}
	med := func(d []time.Duration) time.Duration {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)/2]
	}
	t.Logf("MEASURE sqlite InsertMessage median %v, CommitStep with one send median %v, over %d calls each; load before %s, after %s",
		med(inserts), med(commits), reps, before, load())
}
