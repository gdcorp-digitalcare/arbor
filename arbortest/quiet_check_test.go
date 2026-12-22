package arbortest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The activity check reads the ledger and then the Activity view; a step
// committed between the two reads makes them disagree. It runs only once the
// node has stopped, so nothing steps while it reads.
func TestTheActivityCheckRunsOnAStoppedNode(t *testing.T) {
	var mu sync.Mutex
	var seen []bool
	activityCheckRanStopped = func(stopped bool) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, stopped)
	}
	t.Cleanup(func() { activityCheckRanStopped = nil })
	t.Run("node", func(t *testing.T) { New(t) })
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []bool{true}, seen, "the check ran once, after the node stopped")
}

// errRecorder is a testing.TB that records what the harness reports and holds the
// cleanups for the test to run, so a failure the harness finds at a node's end
// is data and not the test's own failure.
type errRecorder struct {
	testing.TB
	errs     []string
	cleanups []func()
}

func (r *errRecorder) Errorf(f string, a ...any) { r.errs = append(r.errs, sprintf(f, a...)) }
func (r *errRecorder) Error(a ...any)            { r.errs = append(r.errs, sprint(a...)) }
func (r *errRecorder) Failed() bool              { return len(r.errs) > 0 }
func (r *errRecorder) Cleanup(f func())          { r.cleanups = append(r.cleanups, f) }
func (r *errRecorder) runCleanups() {
	for i := len(r.cleanups) - 1; i >= 0; i-- {
		r.cleanups[i]()
	}
}

// A step with no activity note fails the check on a node that has finished.
func TestAStepWithNoActivityNoteFailsTheCheckOnAQuietNode(t *testing.T) {
	rec := &errRecorder{TB: t}
	n := New(rec)
	n.Stop()
	ctx := context.Background()
	s := n.App.Stores.Coord
	t0 := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	sid, agent := "care.ses-1", "care.one-1"
	raw := func(x string) json.RawMessage { return json.RawMessage(x) }
	ses := domain.Session{ID: sid, Status: domain.SessionRunning, EntryAgent: agent, CreatedAt: t0,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "d1", Manifest: raw(`{"app":"care","roots":["one"],"session":{"exposed":["one"]},"agents":{"one":{"modules":{}}}}`)}}
	one := domain.Agent{ID: agent, SessionID: sid, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0}
	boot := domain.Message{ID: "care.boot-1", SessionID: sid, ToAgent: agent, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}
	require.NoError(t, s.CreateSession(ctx, ses, []domain.Agent{one}, []domain.Message{boot}, nil))
	c, ok, err := s.ClaimAgent(ctx, agent, "node-a", 30*time.Second, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning}}, t0))

	rec.runCleanups()
	require.NotEmpty(t, rec.errs, "the check fails the test that wrote a step with no note")
	assert.True(t, strings.Contains(strings.Join(rec.errs, "\n"), "has no activity note"), "%v", rec.errs)
}

func sprintf(f string, a ...any) string { return fmt.Sprintf(f, a...) }
func sprint(a ...any) string            { return fmt.Sprint(a...) }
