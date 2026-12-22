package arbortest

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// watchFixture is a ledgerWatch over one session of a bare memory store (no
// node runs on it, so nothing moves but what the test writes), its full
// reads counted.
type watchFixture struct {
	t     *testing.T
	s     *memory.CoordinationStore
	w     *ledgerWatch
	full  int
	sid   string
	agent string
	t0    time.Time
}

func newWatchFixture(t *testing.T) *watchFixture {
	ctx := context.Background()
	f := &watchFixture{t: t, s: memory.NewCoordinationStore(), sid: "care.ses-1", agent: "care.one-1", t0: time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)}
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	ses := domain.Session{ID: f.sid, Status: domain.SessionRunning, EntryAgent: f.agent, CreatedAt: f.t0,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "d1", Manifest: raw(`{"app":"care","roots":["one"],"session":{"exposed":["one"]},"agents":{"one":{"modules":{}}}}`)}}
	one := domain.Agent{ID: f.agent, SessionID: f.sid, DefinitionURN: "care:one:1", Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: f.t0.Add(6 * time.Hour), CreatedAt: f.t0}
	boot := domain.Message{ID: "care.boot-1", SessionID: f.sid, ToAgent: f.agent, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: f.t0, CreatedAt: f.t0}
	require.NoError(t, f.s.CreateSession(ctx, ses, []domain.Agent{one}, []domain.Message{boot}, nil))
	f.w = &ledgerWatch{
		probe: func() (ledgerMark, bool) {
			return markOf(domain.SessionSnapshotOf(ctx, f.s, domain.SnapshotQuery{SessionIDs: []string{f.sid}}))
		},
		full: func() usecase.ReadLedgerResult {
			f.full++
			snap, err := domain.SessionSnapshotOf(ctx, f.s, domain.SnapshotQuery{SessionIDs: []string{f.sid}, Ledger: true, Steps: true})
			require.NoError(t, err)
			return usecase.ReadLedgerResult{Session: snap.Session, Agents: snap.Agents, Entries: snap.Entries, Steps: snap.Steps}
		},
	}
	return f
}

// settle reads until the watch keeps its read (the write before it seen),
// and returns the full read it keeps.
func (f *watchFixture) settle() usecase.ReadLedgerResult {
	f.t.Helper()
	r, fresh := f.w.read()
	require.True(f.t, fresh, "a write since the last full read is read whole at the next read")
	before := f.full
	again, fresh := f.w.read()
	require.False(f.t, fresh, "nothing moved: the last full read kept")
	require.Equal(f.t, before, f.full)
	assert.Equal(f.t, r, again)
	return r
}

func (f *watchFixture) claim() domain.Claim {
	f.t.Helper()
	c, ok, err := f.s.ClaimAgent(context.Background(), f.agent, "node-a", 30*time.Second, f.t0)
	require.NoError(f.t, err)
	require.True(f.t, ok)
	return c
}

func entriesOf(r usecase.ReadLedgerResult, entry string) []domain.LedgerEntry {
	var out []domain.LedgerEntry
	for _, e := range r.Entries {
		if e.Entry == entry {
			out = append(out, e)
		}
	}
	return out
}

// A wait on a session that does not move reads its ledger whole once, then
// only every fullEvery-th read (for a condition that reads more than the
// ledger); every other read is the cheap one.
func TestAWatchOnAStillSessionReadsTheLedgerWholeOnlyEveryFullEvery(t *testing.T) {
	f := newWatchFixture(t)
	_, fresh := f.w.read()
	require.True(t, fresh, "the first read is a full one")
	for i := 1; i < fullEvery; i++ {
		_, fresh := f.w.read()
		require.False(t, fresh, "read %d of a still session", i+1)
	}
	assert.Equal(t, 1, f.full, "one full read in %d", fullEvery)
	_, fresh = f.w.read()
	assert.True(t, fresh, "the %d-th read since the last full one is full regardless", fullEvery+1)
	assert.Equal(t, 2, f.full)
	for i := 1; i < fullEvery; i++ {
		_, fresh := f.w.read()
		require.False(t, fresh)
	}
	assert.Equal(t, 2, f.full, "and the count starts again")
}

// Every kind of change a full read can show moves the mark, so the next
// read is a full one: a new row, a step, a message's consumption and its
// withdrawal (each its own position, raising the head by itself), an actor's
// row changed in place (its lease), a due time moved in place (a clock
// advance), the session's row.
func TestEveryChangeTheLedgerShowsMakesTheNextReadAFullOne(t *testing.T) {
	ctx := context.Background()
	f := newWatchFixture(t)
	f.settle()
	head := func() int64 {
		snap, err := domain.SessionSnapshotOf(ctx, f.s, domain.SnapshotQuery{SessionIDs: []string{f.sid}})
		require.NoError(t, err)
		return snap.Head
	}

	// a claim: the actor's row alone (no ledger row)
	c := f.claim()
	r := f.settle()
	require.Equal(t, f.agent, r.Agents[0].ID)
	assert.Equal(t, "node-a", r.Agents[0].LeaseHolder, "the full read after a claim shows it")

	// a step that consumes the boot message and sets a timer: the step, the
	// consumption, the timer's message row
	timerAt := f.t0.Add(10 * time.Minute)
	h0 := head()
	require.NoError(t, coordtest.CommitStamped(ctx, f.s, c.Due, domain.StepCommit{AgentID: f.agent, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning,
			Send: []domain.Send{{To: domain.Address(f.agent), Type: string(domain.KindWake), Body: json.RawMessage(`{"kind":"call_timeout"}`), At: timerAt, ID: "care.timer-1"}}}}, f.t0))
	r = f.settle()
	processed := entriesOf(r, "processed")
	require.Len(t, processed, 1, "the consumption is in the full read")
	steps := entriesOf(r, domain.EntryStep)
	require.Len(t, steps, 1)
	assert.Greater(t, processed[0].Pos, h0, "the consumption has a position of its own, past the head before it")
	assert.NotEqual(t, processed[0].Pos, steps[0].Pos)
	var timer domain.LedgerEntry
	for _, e := range entriesOf(r, "message") {
		if e.Kind == string(domain.KindWake) {
			timer = e
		}
	}
	require.NotZero(t, timer.Seq, "the timer's row is in the full read")

	// a clock advance: the timer's due time moved in place, beside a fact
	// and the session's clock offset
	_, err := f.s.AdvanceClock(ctx, f.sid, time.Minute, f.t0)
	require.NoError(t, err)
	r = f.settle()
	for _, e := range entriesOf(r, "message") {
		if e.Seq == timer.Seq {
			require.NotNil(t, e.DeliverAt)
			assert.True(t, e.DeliverAt.Equal(timerAt.Add(-time.Minute)), "the moved due time is in the full read: %s", e.DeliverAt)
		}
	}

	// the timer withdrawn: the step and the withdrawal
	h0 = head()
	require.NoError(t, coordtest.CommitStamped(ctx, f.s, c.Due, domain.StepCommit{AgentID: f.agent, Epoch: c.Agent.Epoch, Step: 2, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Withdraw: []string{"care.timer-1"}, Done: true}}, f.t0))
	r = f.settle()
	withdrawn := entriesOf(r, domain.EntryWithdrawn)
	require.Len(t, withdrawn, 1, "the withdrawal is in the full read")
	assert.Greater(t, withdrawn[0].Pos, h0, "the withdrawal has a position of its own, past the head before it")

	// the lease released: the actor's row alone again
	require.NoError(t, f.s.ReleaseLease(ctx, f.agent, c.Agent.Epoch))
	r = f.settle()
	assert.Empty(t, r.Agents[0].LeaseHolder)

	// a message from outside: a new row
	_, _, err = f.s.InsertMessage(ctx, domain.Message{ID: "care.msg-1", SessionID: f.sid, ToAgent: f.agent, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"hi"}`), DeliverAt: f.t0, CreatedAt: f.t0}, f.t0)
	require.NoError(t, err)
	before := len(r.Entries)
	r = f.settle()
	assert.Len(t, r.Entries, before+1, "the new row is in the full read")
	assert.Equal(t, head(), r.Entries[len(r.Entries)-1].Pos)

	// the message consumed: its consumption at a position of its own
	c = f.claim()
	h0 = head()
	require.NoError(t, coordtest.CommitStamped(ctx, f.s, c.Due, domain.StepCommit{AgentID: f.agent, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: []int64{c.Due[0].Seq}, Done: true}}, f.t0))
	r = f.settle()
	processed = entriesOf(r, "processed")
	require.Len(t, processed, 2)
	assert.Greater(t, processed[1].Pos, h0, "the consumption has a position of its own, past the head before it")
}

// A cheap read that fails says nothing: the read is a full one.
func TestAWatchWhoseCheapReadFailsReadsWhole(t *testing.T) {
	f := newWatchFixture(t)
	f.settle()
	f.s.FailNext("SessionSnapshot", domain.Unavailable("down", nil))
	_, fresh := f.w.read()
	assert.True(t, fresh)
	_, fresh = f.w.read()
	assert.True(t, fresh, "and the next, having no mark to compare")
	_, fresh = f.w.read()
	assert.False(t, fresh, "then the mark answers again")
}
