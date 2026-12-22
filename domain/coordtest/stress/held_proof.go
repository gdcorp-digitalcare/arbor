package stress

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// dropsTheTimer is a store whose commit keeps a held call's record and
// forgets its timer: CommitStep with the record in its state commits
// without the wake it sent itself (a hold that is not all or none).
type dropsTheTimer struct{ Store }

func (d dropsTheTimer) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if _, held := domain.HeldOf(c.Out.State); held {
		c.Out.Send = slices.DeleteFunc(slices.Clone(c.Out.Send), func(s domain.Send) bool { return s.Type == string(domain.KindWake) })
	}
	return d.Store.CommitStep(ctx, c, now)
}

// keepsTheTimer is a store whose commit forgets what a step withdraws: the
// step that settles a call clears the record and takes the answer, and the
// call's timer stays pending, to reach the actor stale.
type keepsTheTimer struct{ Store }

func (k keepsTheTimer) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	c.Out.Withdraw = nil
	return k.Store.CommitStep(ctx, c, now)
}

// HeldCallChecks shows, on the store f makes, that the invariants of held
// calls (held_invariants.go) catch a store that breaks them and pass the
// store itself. Each case is a script of calls one after another, then the
// invariants read over what the store holds. On the store wrapped in the
// broken one the invariant must report exactly the violations named, and
// no other invariant any; on the store itself, none.
func HeldCallChecks(t *testing.T, store string, f Factory) {
	t.Helper()
	for _, c := range []struct {
		name, invariant string
		wrap            func(Store) Store
		want            []string // substrings, one violation each
		script          func(ctx context.Context, t *testing.T, s Store)
	}{
		{"a hold that commits the record without its timer", "HeldCallsKeepTheirTimers", func(s Store) Store { return dropsTheTimer{s} },
			[]string{"x holds call call1 and its timeout is not pending"}, hold},
		{"a settling step whose withdrawal is lost", "HeldCallsKeepTheirTimers", func(s Store) Store { return keepsTheTimer{s} },
			[]string{"x does not hold call call1, yet its timeout is still pending"}, answer},
		{"a settling step on the store", "HeldCallsKeepTheirTimers", func(s Store) Store { return s }, nil, answer},
		{"a kill of the holder and the answer after it", "NoCallMessageAfterAClose", func(s Store) Store { return s }, nil, killedThenAnswered},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := f(t)
			if h.Close != nil {
				defer h.Close()
			}
			s := c.wrap(h.Store)
			ctx := context.Background()
			ses := domain.Session{ID: "s1", Definition: domain.Definition{App: App, Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
			x := domain.Agent{ID: "x", SessionID: "s1", DefinitionURN: App + ":x:1", Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
			if err := s.CreateSession(ctx, ses, []domain.Agent{x}, nil, nil); err != nil {
				t.Fatalf("%s: create: %v", store, err)
			}
			c.script(ctx, t, s)
			now := t0.Add(time.Minute)
			snap, err := Observe(ctx, s, []string{"s1"}, nil, now)
			if err != nil {
				t.Fatalf("%s: observe: %v", store, err)
			}
			var got []string
			for _, v := range Check(snap, Facts{}) {
				got = append(got, v.Invariant+": "+v.Detail)
			}
			if len(got) != len(c.want) {
				t.Fatalf("%s: want %d violation(s) of %s, got %d:\n%s", store, len(c.want), c.invariant, len(got), strings.Join(got, "\n"))
			}
			for i, w := range c.want {
				if !strings.HasPrefix(got[i], c.invariant+": ") || !strings.Contains(got[i], w) {
					t.Fatalf("%s: violation %d: want %s with %q, got %q", store, i, c.invariant, w, got[i])
				}
			}
		})
	}
	t.Run("an answer after a close, and a timeout left unread", func(t *testing.T) {
		// what a store that stored an answer for a closed actor, or whose
		// close left its timer unread, shows (no store is asked to: the
		// calls that would make it are the refusals of the kernel)
		closed := domain.Agent{ID: "x", SessionID: "s1", Status: domain.AgentClosed, ClosedPos: 5}
		wake := domain.Message{Seq: 4, ToAgent: "x", Kind: domain.KindWake, Payload: raw(`{"kind":"call_timeout","call_id":"call1"}`)}
		snap := &Snapshot{Sessions: map[string]*SessionView{"s1": {
			Session: domain.Session{ID: "s1"}, Agents: []domain.Agent{closed},
			Ledger: []domain.LedgerEntry{{Pos: 9, Entry: "message", Seq: 8, ToAgent: "x", Kind: string(domain.KindClientEvent),
				Payload: raw(`{"subtype":"call_answer","call_id":"call1","kind":"result"}`)}},
			Due: map[string][]domain.Message{"x": {wake}},
		}}}
		got := noCallMessageAfterAClose(snap, Facts{})
		if len(got) != 2 || !strings.Contains(got[0], "x closed at 5, and a call's answer (call call1) was stored for it at 9") ||
			!strings.Contains(got[1], "x is closed with the timeout of call call1 (message 4) due and unread") {
			t.Fatalf("%s: want the stored answer and the unread timeout, got %q", store, got)
		}
	})
}

// The scripts. Each is a node's turns on x: the hold, the answer, the turn
// that takes it.

func claimX(ctx context.Context, t *testing.T, s Store, at time.Time) domain.Claim {
	t.Helper()
	c, won, err := s.ClaimAgent(ctx, "x", "node-a", TTL, at)
	if err != nil || !won {
		t.Fatalf("claim: %v %v", won, err)
	}
	return c
}

func commitX(ctx context.Context, t *testing.T, s Store, c domain.Claim, step int, out domain.Step, at time.Time) {
	t.Helper()
	if err := s.CommitStep(ctx, domain.StepCommit{AgentID: "x", Epoch: c.Agent.Epoch, Step: step, Node: "node-a", Out: out}, at); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// hold: x's first turn holds call1, its timeout due a minute on.
func hold(ctx context.Context, t *testing.T, s Store) {
	t.Helper()
	c := claimX(ctx, t, s, t0)
	st := domain.Step{Recorded: raw(`[{"hold":1}]`), Status: domain.AgentRunning}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	holdCall(&st, &c.Agent, "call1", "w1", t0, t0.Add(time.Minute))
	commitX(ctx, t, s, c, 1, st, t0)
}

// answer: x holds call1, the answer is posted, and x's next turn takes it,
// clears the record and withdraws the timer.
func answer(ctx context.Context, t *testing.T, s Store) {
	t.Helper()
	hold(ctx, t, s)
	a, err := s.GetAgent(ctx, "x")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	m := answerMessage("ans1", &a, "call1", t0.Add(time.Second))
	if _, _, err := s.InsertMessage(ctx, m, t0.Add(time.Second)); err != nil {
		t.Fatalf("answer: %v", err)
	}
	c := claimX(ctx, t, s, t0.Add(2*time.Second))
	st := domain.Step{Recorded: raw(`[{"answered":1}]`), Done: true}
	for _, x := range c.Due {
		st.Consumed = append(st.Consumed, x.Seq)
	}
	settleHeld(&st, &c.Agent, c.Due)
	commitX(ctx, t, s, c, 1, st, t0.Add(2*time.Second))
}

// killedThenAnswered: x holds call1, a kill closes it, and the answer
// posted after is refused as closed, with nothing stored for x.
func killedThenAnswered(ctx context.Context, t *testing.T, s Store) {
	t.Helper()
	hold(ctx, t, s)
	if _, err := s.KillSubtree(ctx, "x", t0.Add(time.Second)); err != nil {
		t.Fatalf("kill: %v", err)
	}
	a, err := s.GetAgent(ctx, "x")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	m := answerMessage("ans1", &a, "call1", t0.Add(2*time.Second))
	if _, _, err := s.InsertMessage(ctx, m, t0.Add(2*time.Second)); !domain.HasCode(err, domain.CodeAgentClosed) {
		t.Fatalf("an answer to a killed actor: want %s, got %v", domain.CodeAgentClosed, err)
	}
}
