package usecase_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// A fork re-keys the state of an actor that names another actor it copies,
// so the note of the step that wrote that state names the re-keyed document,
// kept in the fork's own home: the fork of the fork then starts from a state
// its note holds (it was refused as "written outside a step"), and a read of
// the state at the step gives the fork's ids.
func TestAForkOfAForkNamesItsOwnStateDocuments(t *testing.T) {
	f := newForkFixture(t)
	ctx := f.ctx
	blobs := memory.NewArtifactStore()
	ses := domain.Session{ID: "s2", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, EntryAgent: "alpha", CreatedAt: T0,
		Caps:   domain.BudgetConfig{}.Caps(5000),
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust"}, Actions: []domain.Action{domain.ActionRead}}}}
	mk := func(id string) domain.Agent {
		return domain.Agent{ID: id, SessionID: "s2", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`),
			MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	}
	boot := domain.Message{ID: "b2", SessionID: "s2", ToAgent: "alpha", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: T0, CreatedAt: T0}
	require.NoError(t, f.coord.CreateSession(ctx, ses, []domain.Agent{mk("alpha"), mk("beta")}, []domain.Message{boot}, nil))
	state := json.RawMessage(`{"peer":"beta","n":1}`)
	keepDoc(t, blobs, "s2", state)
	c, ok, err := f.coord.ClaimAgent(ctx, "alpha", "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: "alpha", Epoch: c.Agent.Epoch, Step: 1,
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, State: state, Status: domain.AgentRunning, Done: true,
			Notes: []domain.Note{domain.StateNoteAfter(state, "")}}}, T0))
	require.NoError(t, f.coord.ReleaseLease(ctx, "alpha", c.Agent.Epoch))

	uc := usecase.ForkSession{Coord: f.coord, Clock: f.clock, IDs: f.ids, Dev: true, States: usecase.StateDocs{Artifacts: blobs}}
	head := func(sid string) int64 {
		l, err := f.coord.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		return l[len(l)-1].Pos
	}
	check := func(res usecase.ForkSessionResult, alpha, beta string) {
		t.Helper()
		a, err := f.coord.GetAgent(ctx, res.Agents[alpha])
		require.NoError(t, err)
		assert.JSONEq(t, `{"peer":"`+res.Agents[beta]+`","n":1}`, string(a.State), "the state names the fork's own actor")
		es, err := f.coord.ActorLedger(ctx, res.Session.ID, a.ID, 0, 0, false)
		require.NoError(t, err)
		var noted string
		for _, e := range es {
			if e.Kind == domain.ActorRecorded && e.Recorded != nil {
				if ch, ok := domain.StateChangeOf(e.Recorded.Notes); ok {
					noted = ch.SHA256
				}
			}
		}
		assert.Equal(t, domain.StateHash(a.State), noted, "the step's note holds the hash of the re-keyed state")
		_, data, err := blobs.Get(ctx, res.Session.ID, domain.StateRef(noted))
		require.NoError(t, err, "the document is kept in the fork's own home")
		assert.JSONEq(t, string(a.State), string(data))
	}

	f.clock.Advance(time.Hour)
	r1, err := call(f.operator, f.coord, "s2", "", uc.Do, usecase.ForkSessionCmd{At: head("s2")})
	require.NoError(t, err)
	check(r1, "alpha", "beta")
	r2, err := call(f.operator, f.coord, r1.Session.ID, "", uc.Do, usecase.ForkSessionCmd{At: head(r1.Session.ID)})
	require.NoError(t, err, "the fork of a fork starts from the state its note holds")
	check(r2, r1.Agents["alpha"], r1.Agents["beta"])
}

// spyBlobs records every ref read with Get, by session.
type spyBlobs struct {
	domain.ArtifactStore
	mu   sync.Mutex
	gets []string
}

func (s *spyBlobs) Get(ctx context.Context, sessionID, ref string) (domain.Artifact, []byte, error) {
	s.mu.Lock()
	s.gets = append(s.gets, sessionID+"/"+ref)
	s.mu.Unlock()
	return s.ArtifactStore.Get(ctx, sessionID, ref)
}

// A fork re-keys the documents of the actors it copies only: the state
// documents an actor it does not copy kept are never read.
func TestAForkReadsNoStateDocumentOfAnActorItDoesNotCopy(t *testing.T) {
	f := newForkFixture(t)
	ctx := f.ctx
	mem := memory.NewArtifactStore()
	blobs := &spyBlobs{ArtifactStore: mem}
	ses := domain.Session{ID: "s3", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, EntryAgent: "alpha", CreatedAt: T0,
		Caps:   domain.BudgetConfig{}.Caps(5000),
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust"}, Actions: []domain.Action{domain.ActionRead}}}}
	mk := func(id, parent string) domain.Agent {
		return domain.Agent{ID: id, SessionID: "s3", ParentID: parent, DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`),
			MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	}
	// gamma is a child no spawn event of the origin names: the fork does not copy it
	require.NoError(t, f.coord.CreateSession(ctx, ses, []domain.Agent{mk("alpha", ""), func() domain.Agent { g := mk("gamma", "alpha"); g.Path = "alpha/gamma"; return g }()},
		[]domain.Message{
			{ID: "b3", SessionID: "s3", ToAgent: "alpha", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: T0, CreatedAt: T0},
			{ID: "b4", SessionID: "s3", ToAgent: "gamma", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: T0, CreatedAt: T0},
		}, nil))
	docs := map[string]json.RawMessage{"alpha": json.RawMessage(`{"peer":"alpha","n":1}`), "gamma": json.RawMessage(`{"gamma":true}`)}
	hashes := map[string]string{}
	for id, st := range docs {
		hashes[id] = keepDoc(t, mem, "s3", st)
		c, ok, err := f.coord.ClaimAgent(ctx, id, "n", time.Minute, T0)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1,
			Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, State: st, Status: domain.AgentRunning, Done: true,
				Notes: []domain.Note{domain.StateNoteAfter(st, "")}}}, T0))
		require.NoError(t, f.coord.ReleaseLease(ctx, id, c.Agent.Epoch))
	}
	l, err := f.coord.LedgerSince(ctx, "s3", 0, 0)
	require.NoError(t, err)
	at := l[len(l)-1].Pos

	uc := usecase.ForkSession{Coord: f.coord, Clock: f.clock, IDs: f.ids, Dev: true, States: usecase.StateDocs{Artifacts: blobs}}
	f.clock.Advance(time.Hour)
	res, err := call(f.operator, f.coord, "s3", "", uc.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	require.NotEmpty(t, res.Agents["alpha"])
	require.Empty(t, res.Agents["gamma"], "the fork does not copy gamma")

	blobs.mu.Lock()
	defer blobs.mu.Unlock()
	assert.Contains(t, blobs.gets, "s3/"+domain.StateRef(hashes["alpha"]), "the copied actor's document is read")
	assert.NotContains(t, blobs.gets, "s3/"+domain.StateRef(hashes["gamma"]), "the uncopied actor's document is never read")
}
