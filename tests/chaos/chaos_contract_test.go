package chaos_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/artifacttest"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/domain/ephemeraltest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// The chaos decorator's contract (chaos.go, docs/2026-10-21-design-eval.md §10): over
// any stores, a session's kernel rows fault that session's calls alone,
// counted per actor, and nothing else changes. Run on the memory stores
// and on SQLite here, on Postgres and Redis in chaos_integration_test.go;
// a difference between them is a bug in the decorator.

var chaosT0 = time.Date(2026, 10, 22, 9, 0, 0, 0, time.UTC)

const chaosTTL = 30 * time.Second

// elsewhere is a session no scenario writes, armed with every kernel row
// on every call while the stores' own suites run over the decorator: a
// row never reaches another session's calls.
func elsewhere() domain.Intercepts {
	return domain.Intercepts{{Cutpoint: "kernel:commit", Mode: "fault"}, {Cutpoint: "kernel:lease", Mode: "fault"},
		{Cutpoint: "kernel:ephemeral", Mode: "fault"}, {Cutpoint: "kernel:artifact", Mode: "fault"}}
}

// chaosOver is the decorator over stores with elsewhere armed.
func chaosOver(s arbor.Stores) arbor.Stores {
	c := arbor.NewChaos(s)
	c.Arm("chaos-elsewhere", elsewhere())
	return c.Stores()
}

// The stores' own contract suites pass through the decorator: with no row
// of their sessions armed it changes nothing.
func TestChaosIsANoOpForOtherSessions_Memory(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		return chaosOver(arbor.Stores{Coord: memory.NewCoordinationStore()}).Coord
	})
	ephemeraltest.Run(t, func(t *testing.T) domain.EphemeralStore {
		return chaosOver(arbor.Stores{Ephemeral: memory.NewEphemeralStore()}).Ephemeral
	})
	artifacttest.Run(t, func(t *testing.T) domain.ArtifactStore {
		return chaosOver(arbor.Stores{Artifacts: memory.NewArtifactStore()}).Artifacts
	})
}

func TestChaosIsANoOpForOtherSessions_SQLite(t *testing.T) {
	coordtest.RunSkipping(t, func(t *testing.T) domain.CoordinationStore {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		return chaosOver(arbor.Stores{Coord: s}).Coord
	}, map[string]string{"Bindings/StreamPrevIsTheDefinitionsOnGeneratedSessions": "the generated case costs seconds on SQLite under the race detector; its shapes that were wrong are two hand-written cases of this suite, and its six seeds run in the store's integration run (store/sqlite/streamprev_full_test.go)"})
	artifacttest.Run(t, func(t *testing.T) domain.ArtifactStore {
		a, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
		require.NoError(t, err)
		return chaosOver(arbor.Stores{Artifacts: a}).Artifacts
	})
}

func TestChaosContract_Memory(t *testing.T) {
	runChaosContract(t, func(t *testing.T) arbor.Stores {
		return arbor.Stores{Coord: memory.NewCoordinationStore(), Ephemeral: memory.NewEphemeralStore(), Artifacts: memory.NewArtifactStore()}
	})
}

func TestChaosContract_SQLite(t *testing.T) {
	runChaosContract(t, func(t *testing.T) arbor.Stores {
		s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		a, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
		require.NoError(t, err)
		return arbor.Stores{Coord: s, Ephemeral: memory.NewEphemeralStore(), Artifacts: a}
	})
}

// chaosForest writes session id with two roots, a and b, each booted:
// the boot's commit is each one's first.
type chaosForest struct {
	session string
	a, b    string
}

func newChaosForest(t *testing.T, s domain.CoordinationStore, id string) chaosForest {
	t.Helper()
	ctx := context.Background()
	f := chaosForest{session: id, a: id + "-a", b: id + "-b"}
	ses := domain.Session{ID: id, Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "d1",
		Manifest: json.RawMessage(`{"app":"care","roots":["a","b"], "session": {"exposed": ["a", "b"]},"agents":{"a":{"modules":{}},"b":{"modules":{}}}}`), Params: json.RawMessage(`{}`)},
		Status: domain.SessionRunning, EntryAgent: f.a, CreatedAt: chaosT0}
	var roots []domain.Agent
	var boots []domain.Message
	for _, a := range []string{f.a, f.b} {
		roots = append(roots, domain.Agent{ID: a, SessionID: id, DefinitionURN: "care:" + a + ":1", Status: domain.AgentInitializing,
			State: json.RawMessage(`{}`), MaxLifetimeAt: chaosT0.Add(6 * time.Hour), CreatedAt: chaosT0})
		boots = append(boots, domain.Message{ID: a + "-boot", SessionID: id, ToAgent: a, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: chaosT0, CreatedAt: chaosT0})
	}
	require.NoError(t, s.CreateSession(ctx, ses, roots, boots, nil))
	return f
}

// claim claims agent on node-a; its due messages' seqs.
func chaosClaim(t *testing.T, s domain.CoordinationStore, agent string) (int64, []int64) {
	t.Helper()
	c, ok, err := s.ClaimAgent(context.Background(), agent, "node-a", chaosTTL, chaosT0)
	require.NoError(t, err)
	require.True(t, ok, "claimed %s", agent)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	return c.Agent.Epoch, seqs
}

// boot commits agent's boot turn, its first commit.
func chaosBoot(t *testing.T, s domain.CoordinationStore, agent string) error {
	t.Helper()
	epoch, due := chaosClaim(t, s, agent)
	err := s.CommitStep(context.Background(), domain.StepCommit{AgentID: agent, Epoch: epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: due, Status: domain.AgentRunning, Done: true}}, chaosT0)
	if err == nil {
		require.NoError(t, s.ReleaseLease(context.Background(), agent, epoch))
	}
	return err
}

// post gives agent a message and claims it: the epoch and the batch.
func chaosPost(t *testing.T, s domain.CoordinationStore, f chaosForest, agent, text string) (int64, []int64) {
	t.Helper()
	_, _, err := s.InsertMessage(context.Background(), domain.Message{ID: agent + "-" + text, SessionID: f.session, ToAgent: agent, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"` + text + `"}`), DeliverAt: chaosT0, CreatedAt: chaosT0}, chaosT0)
	require.NoError(t, err)
	return chaosClaim(t, s, agent)
}

func chaosStep(agent string, epoch int64, n int, consumed []int64) domain.StepCommit {
	return domain.StepCommit{AgentID: agent, Epoch: epoch, Step: n, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: consumed}}
}

// marker is a crash marker (the kernel's record of a crash, a non-final
// step with a turn_crashed fact marked by its own epoch).
func chaosMarker(agent string, epoch int64, n int) domain.StepCommit {
	p, _ := json.Marshal(domain.TurnCrashedPayload{Epoch: epoch, Step: n, Reason: domain.TurnEndCrash, Recorded: domain.TurnCrashedMarked})
	return domain.StepCommit{AgentID: agent, Epoch: epoch, Step: n, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: []domain.Send{{To: domain.ToNoOne, Type: domain.LedgerEventTurnCrashed, Body: p}}}}
}

func chaosSteps(t *testing.T, s domain.CoordinationStore, agent string, epoch int64) int {
	t.Helper()
	st, err := s.LoadSteps(context.Background(), agent, epoch)
	require.NoError(t, err)
	return len(st)
}

func runChaosContract(t *testing.T, open func(t *testing.T) arbor.Stores) {
	ctx := context.Background()

	// kernel:commit refuses the actor's k-th step commit as unavailable,
	// retryable, applying nothing; each actor counts its own; a crash
	// marker (the kernel's record of the fault) is neither counted nor
	// refused; another session's commits are untouched.
	t.Run("Commit", func(t *testing.T) {
		raw := open(t)
		c := arbor.NewChaos(raw)
		s := c.Stores().Coord
		c.Arm("chaos-a", domain.Intercepts{{Cutpoint: "kernel:commit", Mode: "fault", Every: 2}})
		f := newChaosForest(t, s, "chaos-a")
		calm := newChaosForest(t, s, "chaos-calm")
		require.NoError(t, chaosBoot(t, s, f.a), "a's first commit")
		require.NoError(t, chaosBoot(t, s, f.b), "b's first commit: counted apart from a's")

		epoch, due := chaosPost(t, s, f, f.a, "hi")
		err := s.CommitStep(ctx, chaosStep(f.a, epoch, 1, due), chaosT0)
		require.True(t, domain.HasCode(err, domain.CodeUnavailable), "a's second commit: %v", err)
		assert.True(t, domain.As(err).Retryable)
		assert.Contains(t, domain.As(err).Reason, "kernel:commit")
		assert.Zero(t, chaosSteps(t, s, f.a, epoch), "the refused commit applied nothing")
		require.NoError(t, s.CommitStep(ctx, chaosStep(f.a, epoch, 1, due), chaosT0), "the third")
		require.NoError(t, s.CommitStep(ctx, chaosMarker(f.a, epoch, 2), chaosT0), "a marker is the kernel's: never refused")
		err = s.CommitStep(ctx, chaosStep(f.a, epoch, 3, nil), chaosT0)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the fourth, the marker not counted: %v", err)
		assert.Equal(t, 2, chaosSteps(t, s, f.a, epoch))

		require.NoError(t, chaosBoot(t, s, calm.a))
		e2, d2 := chaosPost(t, s, calm, calm.a, "hi")
		require.NoError(t, s.CommitStep(ctx, chaosStep(calm.a, e2, 1, d2), chaosT0), "another session's second commit")
		require.NoError(t, s.CommitStep(ctx, chaosStep(calm.a, e2, 2, nil), chaosT0))
	})

	// kernel:lease loses the actor's lease as its k-th step commits: the
	// lease is let go (as one that lapsed) and the commit is refused as the
	// epoch fence refuses it, conflict.stale_epoch, applying nothing; the
	// next claim takes the actor in a new epoch at once and resumes.
	t.Run("Lease", func(t *testing.T) {
		raw := open(t)
		c := arbor.NewChaos(raw)
		s := c.Stores().Coord
		c.Arm("chaos-l", domain.Intercepts{{Cutpoint: "kernel:lease", Mode: "fault", After: 3, Every: 3}})
		f := newChaosForest(t, s, "chaos-l")
		require.NoError(t, chaosBoot(t, s, f.a))
		epoch, due := chaosPost(t, s, f, f.a, "hi")
		require.NoError(t, s.CommitStep(ctx, chaosStep(f.a, epoch, 1, due), chaosT0), "the second")
		err := s.CommitStep(ctx, chaosStep(f.a, epoch, 2, nil), chaosT0)
		require.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "the third loses the lease: %v", err)
		assert.Contains(t, domain.As(err).Reason, "kernel:lease")
		assert.Equal(t, 1, chaosSteps(t, s, f.a, epoch), "nothing applied")
		a, err := s.GetAgent(ctx, f.a)
		require.NoError(t, err)
		assert.Empty(t, a.LeaseHolder, "the lease is gone")
		cl, ok, err := s.ClaimAgent(ctx, f.a, "node-b", chaosTTL, chaosT0)
		require.NoError(t, err)
		require.True(t, ok, "taken at once, no TTL to wait out")
		assert.Equal(t, epoch+1, cl.Agent.Epoch)
		require.Len(t, cl.Resume, 1, "the successor resumes the committed step")
		err = s.CommitStep(ctx, chaosStep(f.a, epoch, 2, nil), chaosT0)
		assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "the old epoch stays fenced: %v", err)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.a, Epoch: cl.Agent.Epoch, Step: 1, Node: "node-b",
			Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true}}, chaosT0), "the fourth, under the successor")
		require.NoError(t, chaosBoot(t, s, f.b), "b counts its own")
	})

	// kernel:ephemeral fails the session's ephemeral calls, unavailable and
	// retryable, counted per actor (the key's agent; the session's own
	// event stream is no actor's); another session's keys and the fleet's
	// are untouched.
	t.Run("Ephemeral", func(t *testing.T) {
		raw := open(t)
		c := arbor.NewChaos(raw)
		e := c.Stores().Ephemeral
		c.Arm("chaos-e", domain.Intercepts{{Cutpoint: "kernel:ephemeral", Mode: "fault", Every: 2}})
		appendTo := func(k domain.Key) error {
			_, err := e.AppendStream(ctx, k, nil, map[string]string{"kind": "reply"}, domain.AppendOpts{}, chaosT0)
			return err
		}
		mine := domain.OutboxStreamKey("chaos-e", "chaos-e-a")
		require.NoError(t, appendTo(mine))
		err := e.HashSet(ctx, domain.ContextKey("chaos-e", "chaos-e-a"), "f", "v", time.Minute, chaosT0)
		require.True(t, domain.HasCode(err, domain.CodeUnavailable), "a's second call: %v", err)
		assert.True(t, domain.As(err).Retryable)
		require.NoError(t, appendTo(mine), "the third")
		require.NoError(t, appendTo(domain.DeltaStreamKey("chaos-e", "chaos-e-b")), "b's first")
		_, err = e.ReadStreams(ctx, []domain.StreamRead{{Key: mine}}, 10, false, chaosT0)
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "a's fourth, a read: %v", err)
		got, err := e.StreamInfo(ctx, mine, chaosT0)
		require.NoError(t, err, "the fifth")
		assert.Equal(t, 2, got.Length, "what a refused call would have written is not there")
		for i := 0; i < 3; i++ {
			require.NoError(t, appendTo(domain.OutboxStreamKey("chaos-calm", "x")), "another session's")
			require.NoError(t, e.HashSet(ctx, domain.FleetKey(), "n", "v", time.Minute, chaosT0), "the fleet's")
		}
	})

	// kernel:artifact fails the session's artifact writes (Put and
	// SetDescription), unavailable and retryable, counted per actor (a
	// Put's creator); its reads and deletes, and another session's writes,
	// are untouched.
	t.Run("Artifact", func(t *testing.T) {
		raw := open(t)
		c := arbor.NewChaos(raw)
		a := c.Stores().Artifacts
		kept, err := a.Put(ctx, "chaos-r", "text/plain", []byte("before"), "chaos-r-a", chaosT0)
		require.NoError(t, err)
		c.Arm("chaos-r", domain.Intercepts{{Cutpoint: "kernel:artifact", Mode: "fault", After: 2}})
		_, err = a.Put(ctx, "chaos-r", "text/plain", []byte("one"), "chaos-r-a", chaosT0)
		require.NoError(t, err, "a's first")
		_, err = a.Put(ctx, "chaos-r", "text/plain", []byte("two"), "chaos-r-a", chaosT0)
		require.True(t, domain.HasCode(err, domain.CodeUnavailable), "a's second: %v", err)
		assert.True(t, domain.As(err).Retryable)
		_, err = a.Put(ctx, "chaos-r", "text/plain", []byte("two"), "chaos-r-b", chaosT0)
		require.NoError(t, err, "b's first")
		_, data, err := a.Get(ctx, "chaos-r", kept.Ref)
		require.NoError(t, err, "a read")
		assert.Equal(t, "before", string(data))
		list, err := a.List(ctx, "chaos-r")
		require.NoError(t, err)
		assert.Len(t, list, 3, "the refused write wrote nothing")
		_, err = a.Put(ctx, "chaos-calm", "text/plain", []byte("x"), "chaos-r-a", chaosT0)
		require.NoError(t, err, "another session's")
		deleted, err := a.Delete(ctx, "chaos-r", kept.Ref)
		require.NoError(t, err)
		assert.True(t, deleted)
	})

	// The rows go when the session closes (its last actor's close, a kill)
	// or is purged, and Disarm drops them; after that the session's calls
	// reach the stores.
	t.Run("Cleared", func(t *testing.T) {
		raw := open(t)
		c := arbor.NewChaos(raw)
		s, e := c.Stores().Coord, c.Stores().Ephemeral
		rows := domain.Intercepts{{Cutpoint: "kernel:ephemeral", Mode: "fault"}, {Cutpoint: "kernel:commit", Mode: "fault", Every: 1000}}
		key := domain.OutboxStreamKey("chaos-c", "chaos-c-a")
		appendTo := func() error {
			_, err := e.AppendStream(ctx, key, nil, map[string]string{"kind": "reply"}, domain.AppendOpts{}, chaosT0)
			return err
		}
		c.Arm("chaos-c", rows)
		f := newChaosForest(t, s, "chaos-c")
		require.NoError(t, chaosBoot(t, s, f.a))
		require.NoError(t, chaosBoot(t, s, f.b))
		require.Error(t, appendTo())
		assert.True(t, c.Armed("chaos-c"))
		// the session closes as its actors close
		_, err := s.TerminateSession(ctx, f.session, chaosT0)
		require.NoError(t, err)
		for _, id := range []string{f.a, f.b} {
			epoch, due := chaosClaim(t, s, id)
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: epoch, Step: 1, Node: "node-a",
				Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: due, Status: domain.AgentClosed, Done: true}}, chaosT0))
		}
		ses, err := s.GetSession(ctx, f.session)
		require.NoError(t, err)
		require.Equal(t, domain.SessionClosed, ses.Status)
		assert.False(t, c.Armed("chaos-c"), "cleared at the close")
		require.NoError(t, appendTo())

		// a kill closes it at once
		c.Arm("chaos-k", rows)
		k := newChaosForest(t, s, "chaos-k")
		for _, id := range []string{k.a, k.b} {
			_, err := s.KillSubtree(ctx, id, chaosT0)
			require.NoError(t, err)
		}
		assert.False(t, c.Armed("chaos-k"), "cleared at the kill's close")

		// a purge, and Disarm
		c.Arm("chaos-c", rows)
		deleted, err := s.DeleteSession(ctx, "chaos-c")
		require.NoError(t, err)
		require.True(t, deleted)
		assert.False(t, c.Armed("chaos-c"), "cleared at the purge")
		c.Arm("chaos-d", rows)
		c.Disarm("chaos-d")
		assert.False(t, c.Armed("chaos-d"))
		_, err = e.AppendStream(ctx, domain.OutboxStreamKey("chaos-d", "x"), nil, map[string]string{"kind": "reply"}, domain.AppendOpts{}, chaosT0)
		require.NoError(t, err)
	})
}
