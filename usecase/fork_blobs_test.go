package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// blobSpy records every home a read or a copy goes to, and the homes copied
// into.
type blobSpy struct {
	*memory.ArtifactStore
	mu     sync.Mutex
	read   map[string]bool
	copied map[string]bool
	copies int
	failAt int // the nth Copy (1-based) fails as unavailable; 0: none
	// barrier: that many copies wait inside Copy until all are there (gate is
	// closed by the last), or a hang guard ends the wait; maxInside is the
	// most there at once.
	barrier   int
	gate      chan struct{}
	inside    int
	maxInside int
}

func newBlobSpy() *blobSpy {
	return &blobSpy{ArtifactStore: memory.NewArtifactStore(), read: map[string]bool{}, copied: map[string]bool{}}
}

func (s *blobSpy) Get(ctx context.Context, home, ref string) (domain.Artifact, []byte, error) {
	s.mu.Lock()
	s.read[home] = true
	s.mu.Unlock()
	return s.ArtifactStore.Get(ctx, home, ref)
}

func (s *blobSpy) Stat(ctx context.Context, home, ref string) (domain.Artifact, error) {
	s.mu.Lock()
	s.read[home] = true
	s.mu.Unlock()
	return s.ArtifactStore.Stat(ctx, home, ref)
}

func (s *blobSpy) Copy(ctx context.Context, from, to, ref string) error {
	s.mu.Lock()
	s.copied[to] = true
	s.copies++
	fail := s.failAt == s.copies
	s.inside++
	if s.inside > s.maxInside {
		s.maxInside = s.inside
	}
	wait := s.gate
	if s.barrier > 0 && s.inside >= s.barrier && s.gate != nil {
		close(s.gate)
		s.gate = nil
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inside--
		s.mu.Unlock()
	}()
	if wait != nil {
		select {
		case <-wait:
		case <-time.After(10 * time.Second): // a hang guard: a sequential fork never gets here
		}
	}
	if fail {
		return domain.Unavailable("artifact store unavailable: Copy (injected)", nil)
	}
	return s.ArtifactStore.Copy(ctx, from, to, ref)
}

func (s *blobSpy) forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.read = map[string]bool{}
}

// blobFork is a session s1 whose root committed two steps: each noted the
// state it wrote (a document kept in s1's home) and the second recorded a
// tool result's placeholder naming an artifact of s1's home, beside a ref
// of another home (the artifacts module's) that s1's home does not hold.
type blobFork struct {
	forkFixture
	blobs    *blobSpy
	states   []string // the hashes the steps noted
	big      string   // the placeholder's ref
	stranger string   // a ref no s1 home holds
	at       int64
}

func newBlobFork(t *testing.T) blobFork {
	t.Helper()
	ctx := context.Background()
	b := blobFork{blobs: newBlobSpy()}
	b.forkFixture = forkFixture{ctx: ctx, coord: memory.NewCoordinationStore(), clock: memory.NewClock(T0), ids: memory.NewIDGen("f"),
		operator: domain.WithIdentity(ctx, domain.Identity{Subject: "olga", Audience: domain.AudienceEmployee, Scopes: employeeScopes})}
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, EntryAgent: "root", CreatedAt: T0,
		Caps: domain.BudgetConfig{}.Caps(5000)}
	root := domain.Agent{ID: "root", SessionID: "s1", DefinitionURN: "care:front:1", Status: domain.AgentInitializing, State: json.RawMessage(`{}`), MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	boot := domain.Message{ID: "b1", SessionID: "s1", ToAgent: "root", Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: T0, CreatedAt: T0}
	require.NoError(t, b.coord.CreateSession(ctx, ses, []domain.Agent{root}, []domain.Message{boot}, nil))

	big, err := b.blobs.Put(ctx, "s1", "text/plain", []byte("a very large tool result"), "root", T0)
	require.NoError(t, err)
	b.big = big.Ref
	b.stranger = domain.ArtifactRef([]byte("kept by the artifacts module"))

	step := func(n int, state json.RawMessage, recorded string, final bool, status domain.AgentStatus) {
		c, ok, err := b.coord.ClaimAgent(ctx, "root", "n", time.Minute, T0)
		require.NoError(t, err)
		require.True(t, ok)
		hash := domain.StateHash(state)
		_, err = b.blobs.Put(ctx, "s1", domain.StateMIME, domain.StateDocument(state), domain.StateDocCreatedBy, T0)
		require.NoError(t, err)
		b.states = append(b.states, hash)
		require.NoError(t, coordtest.CommitStamped(ctx, b.coord, c.Due, domain.StepCommit{AgentID: "root", Epoch: c.Agent.Epoch, Step: 1,
			Out: domain.Step{Recorded: json.RawMessage(recorded), State: state, Notes: []domain.Note{domain.StateNote(state)}, Consumed: []int64{c.Due[0].Seq}, Status: status, Done: final}}, T0))
		require.NoError(t, b.coord.ReleaseLease(ctx, "root", c.Agent.Epoch))
	}
	step(1, json.RawMessage(`{"n":1}`), `[]`, true, domain.AgentRunning)
	_, _, err = b.coord.InsertMessage(ctx, domain.Message{ID: "m2", SessionID: "s1", ToAgent: "root", Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"x"}`)}, T0)
	require.NoError(t, err)
	rec, err := json.Marshal([]map[string]any{{"output": `{"kind":"tool_result","ref":"` + b.big + `"}`}, {"text": "see " + b.stranger}})
	require.NoError(t, err)
	step(2, json.RawMessage(`{"n":2}`), string(rec), true, domain.AgentRunning)
	l, err := b.coord.LedgerSince(ctx, "s1", 0, 0)
	require.NoError(t, err)
	for _, e := range l {
		if e.ForkPoint {
			b.at = e.Pos
		}
	}
	return b
}

func (b blobFork) forkUse(coord interface {
	domain.Sessions
	domain.Actors
	domain.Bindings
	domain.Ledger
}) usecase.ForkSession {
	return usecase.ForkSession{Coord: coord, Clock: b.clock, IDs: b.ids, Dev: true, States: usecase.StateDocs{Artifacts: b.blobs}}
}

// A fork owns the bytes its copied steps name (F-5): every state document
// their notes record and every artifact their results name is in the fork's
// home once it stands, a ref the origin's home does not hold is left, and
// after the fork nothing is read from the origin's home: its purge takes
// nothing from the fork.
func TestAForkCopiesTheBytesItsStepsNameAndReadsNoneOfItsOrigins(t *testing.T) {
	b := newBlobFork(t)
	u := b.forkUse(b.coord)
	res, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.NoError(t, err)
	fid := res.Session.ID

	for _, h := range b.states {
		_, err := b.blobs.Stat(b.ctx, fid, domain.StateRef(h))
		assert.NoError(t, err, "the fork holds state %s", h)
	}
	_, err = b.blobs.Stat(b.ctx, fid, b.big)
	assert.NoError(t, err, "the fork holds the artifact its placeholder names")
	_, err = b.blobs.Stat(b.ctx, fid, b.stranger)
	assert.True(t, domain.HasCode(err, "not_found"), "a ref of another home is left")
	listed, err := b.blobs.List(b.ctx, fid)
	require.NoError(t, err)
	assert.Len(t, listed, len(b.states)+1, "one copy each, nothing else")

	// the origin's purge, then every read of the fork's bytes
	_, err = b.blobs.DeleteSession(b.ctx, "s1")
	require.NoError(t, err)
	b.blobs.forget()
	docs := usecase.StateDocs{Artifacts: b.blobs}
	for _, h := range b.states {
		_, ok, err := docs.Read(b.ctx, res.Session, h)
		require.NoError(t, err)
		assert.True(t, ok, "the fork reads state %s", h)
	}
	assert.False(t, b.blobs.read["s1"], "no read went to the origin's home")

	// a fork of the fork has the bytes too
	b.blobs.forget()
	l, err := b.coord.LedgerSince(b.ctx, fid, 0, 0)
	require.NoError(t, err)
	var at int64
	for _, e := range l {
		if e.ForkPoint {
			at = e.Pos
		}
	}
	require.NotZero(t, at)
	res2, err := call(b.operator, u.Coord, fid, "", u.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	for _, h := range b.states {
		_, err := b.blobs.Stat(b.ctx, res2.Session.ID, domain.StateRef(h))
		assert.NoError(t, err, "the fork's fork holds state %s", h)
	}
	assert.False(t, b.blobs.read["s1"], "nor did the fork's fork read the purged origin")
}

// A fork whose copy fails is refused whole: the store's error, retryable as
// the store says, no fork row and no blob left in its home; the same fork
// succeeds once the store is back.
func TestAForkWhoseCopyFailsLeavesNoFork(t *testing.T) {
	b := newBlobFork(t)
	u := b.forkUse(b.coord)
	// the second copy fails, after the first stands: the home is removed
	b.blobs.failAt = 2
	_, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error: %v", err)
	assert.True(t, domain.As(err).Retryable)
	require.Len(t, b.blobs.copied, 1, "the fork id the copy went to")
	for home := range b.blobs.copied {
		_, err := b.coord.GetSession(b.ctx, home)
		assert.True(t, domain.HasCode(err, "not_found.session"), "no fork row: %v", err)
		listed, err := b.blobs.List(b.ctx, home)
		require.NoError(t, err)
		assert.Empty(t, listed, "no half fork's bytes")
	}
	ledger, err := b.coord.LedgerSince(b.ctx, "s1", 0, 0)
	require.NoError(t, err)
	assert.NotEmpty(t, ledger, "the origin is untouched")

	// the retry forks
	b.blobs.failAt = 0
	_, err = call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.NoError(t, err)
}

// failingFork is a coordination store whose fork write fails.
type failingFork struct {
	*memory.CoordinationStore
	err error
}

func (f failingFork) ForkSession(context.Context, domain.ForkCmd, time.Time) (domain.Session, error) {
	return domain.Session{}, f.err
}

// A fork the store refused, with an error class with which it certainly wrote
// nothing, leaves no bytes in a home no row names; an outcome that is not
// known (unavailable, internal, a done context) keeps them, since the write
// may still be in flight, and so does a duplicate, whose home may be another
// session's.
func TestAForkTheStoreRefusedLeavesNoBytesAndAnUnknownOutcomeKeepsThem(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		kept bool
	}{
		{"invalid", domain.Invalid("bad fork", domain.FieldDetail("at", "range", "x")), false},
		{"conflict", domain.ErrSessionArchived("s1"), false},
		{"store retry", domain.New(domain.CodeStoreRetry, "rolled back"), false},
		{"not found", domain.NotFound("session", "s1"), false},
		{"forbidden", domain.New(domain.CodeForbidden, "no"), false},
		{"duplicate", domain.New(domain.CodeDuplicate, "exists"), true},
		{"unavailable", domain.Unavailable("timed out", nil), true},
		{"internal", domain.Internal("store", nil), true},
		{"deadline", domain.Unavailable("done", context.DeadlineExceeded), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBlobFork(t)
			u := b.forkUse(failingFork{b.coord, tc.err})
			_, err := call(b.operator, b.coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
			require.Error(t, err)
			require.Len(t, b.blobs.copied, 1)
			for home := range b.blobs.copied {
				listed, err := b.blobs.List(b.ctx, home)
				require.NoError(t, err)
				if tc.kept {
					assert.NotEmpty(t, listed, "the outcome is unknown: the bytes stay")
				} else {
					assert.Empty(t, listed, "the store certainly wrote nothing: the copies were removed")
				}
			}
		})
	}
}

// A write that timed out on the caller's side while the server still has it in
// flight: the caller's read finds no fork row, and the fork commits afterwards.
// The bytes it was made with must be there.
func TestAForkStillInFlightWhenTheCallerReadsItsRowKeepsItsBytes(t *testing.T) {
	b := newBlobFork(t)
	u := b.forkUse(b.coord)
	apply := b.coord.FailNextForkInFlight()
	_, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	require.Len(t, b.blobs.copied, 1)
	var fid string
	for home := range b.blobs.copied {
		fid = home
	}
	_, err = b.coord.GetSession(b.ctx, fid)
	require.True(t, domain.HasCode(err, "not_found.session"), "the fork is not there yet: %v", err)

	require.NoError(t, apply(), "the server finishes the write")
	_, err = b.coord.GetSession(b.ctx, fid)
	require.NoError(t, err, "the fork stands")
	for _, h := range b.states {
		_, err := b.blobs.Stat(b.ctx, fid, domain.StateRef(h))
		assert.NoError(t, err, "with its bytes: state %s", h)
	}
	_, err = b.blobs.Stat(b.ctx, fid, b.big)
	assert.NoError(t, err)
}

// A step that names a state document or a stored tool result the origin's home
// does not hold fails the fork, naming it and the step, with nothing left in a
// home; a ref the origin's home was never meant to hold (the text of a step
// names one the artifacts module keeps) is still skipped.
func TestAForkWhoseStepNamesAMissingBlobIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(b blobFork) string // removes a blob from the origin's home, returns what the reason names
	}{
		{"a state document", func(b blobFork) string {
			_, err := b.blobs.ArtifactStore.Delete(b.ctx, "s1", domain.StateRef(b.states[1]))
			require.NoError(t, err)
			return b.states[1]
		}},
		{"a stored tool result", func(b blobFork) string {
			_, err := b.blobs.ArtifactStore.Delete(b.ctx, "s1", b.big)
			require.NoError(t, err)
			return b.big
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBlobFork(t)
			named := tc.lose(b)
			u := b.forkUse(b.coord)
			_, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
			assert.Contains(t, domain.As(err).Reason, named, "the reason names the blob")
			assert.Contains(t, domain.As(err).Reason, "step", "and the step")
			for home := range b.blobs.copied {
				_, err := b.coord.GetSession(b.ctx, home)
				assert.True(t, domain.HasCode(err, "not_found.session"), "no fork row")
				listed, err := b.blobs.List(b.ctx, home)
				require.NoError(t, err)
				assert.Empty(t, listed, "our refusal is definitive: the home is removed")
			}
		})
	}
}

// The copies run in parallel: with three to make, three are inside Copy at
// once (a barrier the copies wait at, with a hang guard).
func TestAForkCopiesItsBlobsInParallel(t *testing.T) {
	b := newBlobFork(t)
	b.blobs.barrier = 3
	b.blobs.gate = make(chan struct{})
	u := b.forkUse(b.coord)
	_, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, b.blobs.maxInside, 3, "three copies were inside Copy at once")
}

// countLedger counts the reads of the origin's ledger by pages.
type countLedger struct {
	*memory.CoordinationStore
	mu    sync.Mutex
	pages int
}

func (c *countLedger) LedgerSince(ctx context.Context, sid string, after int64, limit int) ([]domain.LedgerEntry, error) {
	c.mu.Lock()
	if sid == "s1" && limit == 500 {
		c.pages++
	}
	c.mu.Unlock()
	return c.CoordinationStore.LedgerSince(ctx, sid, after, limit)
}

// The ledger is read once for what the fork needs of it: a fork with an
// until (which counts the steps it carries) reads no more than one without.
func TestAForkReadsTheLedgerOnceForItsRefsAndItsSteps(t *testing.T) {
	var pages [2]int
	for i, until := range []domain.Until{{}, {Steps: 5}} {
		b := newBlobFork(t)
		c := &countLedger{CoordinationStore: b.coord}
		u := b.forkUse(c)
		_, err := call(b.operator, c, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at, Until: until})
		require.NoError(t, err)
		pages[i] = c.pages
	}
	assert.Positive(t, pages[0])
	assert.Equal(t, pages[0], pages[1], "an until adds no second read of the ledger")
}

// A re-keyed document is put under its new hash and its old hash is never
// copied: one write per document (WriteForkBlobs, the one place the fork
// writes its bytes).
func TestWriteForkBlobsPutsAReKeyedDocumentAndCopiesTheRest(t *testing.T) {
	ctx := context.Background()
	blobs := newBlobSpy()
	old := json.RawMessage(`{"id":"origin"}`)
	keep := json.RawMessage(`{"id":"kept"}`)
	for _, d := range []json.RawMessage{old, keep} {
		_, err := blobs.Put(ctx, "o", domain.StateMIME, domain.StateDocument(d), domain.StateDocCreatedBy, T0)
		require.NoError(t, err)
	}
	renamed := json.RawMessage(`{"id":"fork"}`)
	refs := []usecase.ForkRef{{Ref: domain.StateRef(domain.StateHash(old)), Required: true}, {Ref: domain.StateRef(domain.StateHash(keep)), Required: true}}
	rk := usecase.ForkRekeyed{domain.StateHash(old): {NewHash: domain.StateHash(renamed), Doc: domain.StateDocument(renamed)}}
	n, err := usecase.WriteForkBlobs(ctx, blobs, "o", "f", refs, rk, memory.NewClock(T0))
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	_, err = blobs.Stat(ctx, "f", domain.StateRef(domain.StateHash(renamed)))
	assert.NoError(t, err, "put under its new hash")
	_, err = blobs.Stat(ctx, "f", refs[0].Ref)
	assert.True(t, domain.HasCode(err, "not_found"), "the old hash is not copied")
	_, err = blobs.Stat(ctx, "f", refs[1].Ref)
	assert.NoError(t, err, "the rest is copied")

	bad := usecase.ForkRekeyed{domain.StateHash(old): {NewHash: "feed", Doc: domain.StateDocument(renamed)}}
	_, err = usecase.WriteForkBlobs(ctx, blobs, "o", "g", refs[:1], bad, memory.NewClock(T0))
	assert.True(t, domain.HasCode(err, "internal"), "a document that is not its hash's is refused: %v", err)
}

// A fork the store wrote but whose reply was lost (a COMMIT sent, the
// connection dropped) stands with its bytes: the use case finds its row, keeps
// its home and answers the fork as a success; it never drops the bytes of a
// fork that exists.
func TestAForkWhoseReplyIsLostKeepsItsBytes(t *testing.T) {
	b := newBlobFork(t)
	u := b.forkUse(b.coord)
	b.coord.FailNextAfterApply("ForkSession", nil)
	res, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.NoError(t, err, "the fork stands: its row is read back")
	fid := res.Session.ID
	row, err := b.coord.GetSession(b.ctx, fid)
	require.NoError(t, err, "the fork's rows exist")
	require.NotNil(t, row.ForkedFrom)
	for _, h := range b.states {
		_, err := b.blobs.Stat(b.ctx, fid, domain.StateRef(h))
		assert.NoError(t, err, "the fork's home still holds state %s", h)
	}
	_, err = b.blobs.Stat(b.ctx, fid, b.big)
	assert.NoError(t, err, "and the artifact its placeholder names")
}

// A fork whose write failed and whose row cannot be read tells nothing: its
// bytes are kept, never deleted on a guess, and the error is the write's.
func TestAForkWhoseWriteAndRowReadFailKeepsItsBytes(t *testing.T) {
	b := newBlobFork(t)
	u := b.forkUse(failingForkAndRead{b.coord})
	_, err := call(b.operator, b.coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.Error(t, err)
	require.Len(t, b.blobs.copied, 1)
	for home := range b.blobs.copied {
		listed, err := b.blobs.List(b.ctx, home)
		require.NoError(t, err)
		assert.NotEmpty(t, listed, "the home is kept when the fork's row cannot be told")
	}
}

// failingForkAndRead is a store whose fork write fails and whose session read
// of the fork's id is unavailable.
type failingForkAndRead struct {
	*memory.CoordinationStore
}

func (failingForkAndRead) ForkSession(context.Context, domain.ForkCmd, time.Time) (domain.Session, error) {
	return domain.Session{}, domain.Unavailable("fork write failed (injected)", nil)
}

func (f failingForkAndRead) GetSession(ctx context.Context, id string) (domain.Session, error) {
	if id != "s1" {
		return domain.Session{}, domain.Unavailable("store unavailable: GetSession (injected)", nil)
	}
	return f.CoordinationStore.GetSession(ctx, id)
}

// The copies are bounded: never more than ForkCopyWorkers inside Copy at once,
// however many blobs the fork carries.
func TestAForkCopiesAtMostForkCopyWorkersAtOnce(t *testing.T) {
	ctx := context.Background()
	blobs := newBlobSpy()
	var refs []usecase.ForkRef
	for i := 0; i < 40; i++ {
		a, err := blobs.Put(ctx, "o", "text/plain", []byte(fmt.Sprintf("blob %d", i)), "x", T0)
		require.NoError(t, err)
		refs = append(refs, usecase.ForkRef{Ref: a.Ref})
	}
	blobs.barrier = usecase.ForkCopyWorkers
	blobs.gate = make(chan struct{})
	n, err := usecase.WriteForkBlobs(ctx, blobs, "o", "f", refs, nil, memory.NewClock(T0))
	require.NoError(t, err)
	assert.Equal(t, 40, n)
	assert.Equal(t, usecase.ForkCopyWorkers, blobs.maxInside, "as many at once as workers, and no more")
}

// haltingStore holds every copy but the first until the pool cancels it: the
// first copy to arrive fails, the others block on their context (a hang guard
// of 10 s only), so no timing decides what ran past the failure.
type haltingStore struct {
	*memory.ArtifactStore
	mu        sync.Mutex
	started   int
	succeeded int
	inside    int
}

func (h *haltingStore) Copy(ctx context.Context, from, to, ref string) error {
	h.mu.Lock()
	h.started++
	first := h.started == 1
	h.inside++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.inside--
		h.mu.Unlock()
	}()
	if first {
		return domain.Unavailable("artifact store unavailable: Copy (injected)", nil)
	}
	select {
	case <-ctx.Done():
		return domain.Unavailable("artifact copy canceled", ctx.Err())
	case <-time.After(10 * time.Second): // a hang guard: the pool cancels long before
		h.mu.Lock()
		h.succeeded++
		h.mu.Unlock()
		return h.ArtifactStore.Copy(ctx, from, to, ref)
	}
}

// The first error cancels the rest: the copies held in flight see their context
// end and write nothing, those not yet started never start, and the call
// returns the first error only after every worker has stopped.
func TestTheFirstFailedCopyStopsTheRest(t *testing.T) {
	ctx := context.Background()
	store := &haltingStore{ArtifactStore: memory.NewArtifactStore()}
	var refs []usecase.ForkRef
	for i := 0; i < 200; i++ {
		a, err := store.ArtifactStore.Put(ctx, "o", "text/plain", []byte(fmt.Sprintf("blob %d", i)), "x", T0)
		require.NoError(t, err)
		refs = append(refs, usecase.ForkRef{Ref: a.Ref})
	}
	_, err := usecase.WriteForkBlobs(ctx, store, "o", "f", refs, nil, memory.NewClock(T0))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "injected", "the first error is the one returned")
	assert.Zero(t, store.inside, "no copy is still running")
	assert.Zero(t, store.succeeded, "no held copy ran past the cancellation")
	assert.LessOrEqual(t, store.started, usecase.ForkCopyWorkers, "none started but those the workers held")
	listed, err := store.ArtifactStore.List(ctx, "f")
	require.NoError(t, err)
	assert.Empty(t, listed, "nothing was written")
}

// A fork that would carry more blobs than it may is refused before anything
// is written, with a reason that says so.
func TestAForkOverTheBlobLimitIsRefusedBeforeItCopiesAnything(t *testing.T) {
	b := newBlobFork(t)
	u := b.forkUse(b.coord)
	u.MaxBlobs = 2
	_, err := call(b.operator, u.Coord, "s1", "", u.Do, usecase.ForkSessionCmd{At: b.at})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "limit.fork_blobs"), "%v", err)
	assert.Contains(t, domain.As(err).Reason, "at most 2")
	assert.Zero(t, b.blobs.copies, "nothing was copied")
}
