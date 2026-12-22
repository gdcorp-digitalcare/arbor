//go:build measure

package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// What forking a session of 10,000 steps costs on store/localfs (F-5): wall
// time and the bytes the fork's home holds after it, with the count of
// distinct state documents. Run: go test -tags measure -run
// TestMeasureForkOfALongSession -v ./usecase
func TestMeasureForkOfALongSession(t *testing.T) {
	for _, distinct := range []int{10000, 100} {
		t.Run(fmt.Sprintf("%d_distinct_states", distinct), func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			blobs, err := localfs.NewArtifactStore(dir, memory.NewIDGen("tmp"))
			require.NoError(t, err)
			coord := memory.NewCoordinationStore()
			clock := memory.NewClock(T0)
			ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, EntryAgent: "root", CreatedAt: T0,
				Caps: domain.BudgetConfig{}.Caps(5000)}
			root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`), MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
			boot := domain.Message{ID: "b1", SessionID: "s1", ToAgent: "root", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: T0, CreatedAt: T0}
			require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))
			pad := strings.Repeat("x", 1000)
			for i := 1; i <= 10000; i++ {
				if i > 1 {
					_, _, err := coord.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("m%d", i), SessionID: "s1", ToAgent: "root", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"x"}`)}, T0)
					require.NoError(t, err)
				}
				c, ok, err := coord.ClaimAgent(ctx, "root", "n", time.Minute, T0)
				require.NoError(t, err)
				require.True(t, ok)
				state := json.RawMessage(fmt.Sprintf(`{"n":%d,"pad":%q}`, i%distinct, pad))
				_, err = blobs.Put(ctx, "s1", domain.StateMIME, domain.StateDocument(state), domain.StateDocCreatedBy, T0)
				require.NoError(t, err)
				require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1,
					Out: domain.Step{Recorded: json.RawMessage(`[]`), State: state, Notes: []domain.Note{domain.StateNote(state)}, Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning, Done: true}}, T0))
				require.NoError(t, coord.ReleaseLease(ctx, "root", c.Agent.Epoch))
			}
			l, err := coord.LedgerSince(ctx, "s1", 0, 0)
			require.NoError(t, err)
			var at int64
			for _, e := range l {
				if e.ForkPoint {
					at = e.Pos
				}
			}
			u := usecase.ForkSession{Coord: coord, Clock: clock, IDs: memory.NewIDGen("f"), Dev: true, States: usecase.StateDocs{Artifacts: blobs}}
			op := domain.WithIdentity(ctx, domain.Identity{Subject: "olga", Audience: domain.AudienceEmployee, Scopes: employeeScopes})
			start := time.Now()
			res, err := call(op, coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: at})
			wall := time.Since(start)
			require.NoError(t, err)

			var files int
			var size int64
			require.NoError(t, filepath.Walk(filepath.Join(dir, res.Session.ID), func(p string, fi os.FileInfo, err error) error {
				if os.IsNotExist(err) {
					return nil // no home: the fork wrote no blob
				}
				if err == nil && !fi.IsDir() {
					files++
					size += fi.Size()
				}
				return err
			}))
			t.Logf("MEASURE steps=10000 distinct_states=%d fork_wall=%s fork_home_files=%d fork_home_bytes=%d", distinct, wall, files, size)
		})
	}
}
