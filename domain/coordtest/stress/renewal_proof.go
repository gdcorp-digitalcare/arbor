package stress

import (
	"context"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// renewsClosed is a store that renews what no store may: RenewLeases lists,
// beside what the real call renewed, every actor asked for that is closed
// (the answer of a store that dropped the closed filter, or kept the
// holder of a closed actor). Everything else is the store under it.
type renewsClosed struct{ Store }

func (r renewsClosed) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	got, err := r.Store.RenewLeases(ctx, node, ids, ttl, now)
	if err != nil {
		return got, err
	}
	for _, id := range ids {
		if slices.Contains(got, id) {
			continue
		}
		if a, err := r.Store.GetAgent(ctx, id); err == nil && a.Status == domain.AgentClosed {
			got = append(got, id)
		}
	}
	return got, nil
}

// RenewalChecks shows, on the store f makes, that heldChecks' clauses for a
// closed actor catch a store that renews one. Each case is a script, no
// scheduler and no seed: the calls made one after another on the store and
// logged as the concurrent workers log them (begin, the call, add), then
// heldChecks read over the log. On the store wrapped in renewsClosed the
// one violation must name the clause; on the store itself, none.
func RenewalChecks(t *testing.T, store string, f Factory) {
	t.Helper()
	for _, c := range []struct {
		name, want string
		script     func(ctx context.Context, t *testing.T, w *world, node string)
	}{
		{"a commit's close", "RenewHeld: node-a's renewal (calls 5-6) renewed x, but node-a's commit (calls 3-4) closed it before the renewal began", closeByCommit},
		{"a client's kill", "RenewHeld: node-a's renewal (calls 5-6) renewed x, but client1's kill of x (calls 3-4) closed it before the renewal began", killByClient},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := func(wrap bool) []string {
				h := f(t)
				if h.Close != nil {
					defer h.Close()
				}
				s := h.Store
				if wrap {
					s = renewsClosed{s}
				}
				ctx := context.Background()
				w := &world{s: s, clk: &clock{}, log: &callLog{}}
				ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Release: "1.0.0"}, Status: domain.SessionRunning, CreatedAt: t0}
				x := domain.Agent{ID: "x", SessionID: "s1", DefinitionURN: "care:x:1", Status: domain.AgentInitializing, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
				if err := s.CreateSession(ctx, ses, []domain.Agent{x}, nil, nil); err != nil {
					t.Fatalf("%s: create: %v", store, err)
				}
				c.script(ctx, t, w, "node-a")
				return w.heldChecks()
			}
			got := run(true)
			if len(got) != 1 || got[0] != c.want {
				t.Fatalf("%s: the wrapped store: want one violation %q, got %q", store, c.want, got)
			}
			if got := run(false); len(got) > 0 {
				t.Fatalf("%s: the store itself: %q", store, got)
			}
		})
	}
}

// The scripts: each call is begun, made and logged as the workers log it.

func scriptClaim(ctx context.Context, t *testing.T, w *world, node string) domain.Claim {
	t.Helper()
	now := w.clk.now(rand.New(rand.NewSource(1)))
	begin := w.log.begin()
	c, won, err := w.s.ClaimAgent(ctx, "x", node, TTL, now)
	if err != nil || !won {
		t.Fatalf("claim: %v %v", won, err)
	}
	w.log.add(call{Kind: "claim", By: node, Node: node, Agent: "x", Epoch: c.Agent.Epoch, At: now, Begin: begin, OK: true})
	return c
}

func scriptRenew(ctx context.Context, t *testing.T, w *world, node string) {
	t.Helper()
	now := w.clk.now(rand.New(rand.NewSource(2)))
	begin := w.log.begin()
	got, err := w.s.RenewLeases(ctx, node, []string{"x"}, TTL, now)
	if err != nil {
		t.Fatalf("renew: %v", err)
	}
	w.log.add(call{Kind: "renew", By: node, Node: node, At: now, Begin: begin, OK: true, Renewed: got, Asked: []string{"x"}})
}

// killByClient: the node claims x, a client kills it, the node renews it.
func killByClient(ctx context.Context, t *testing.T, w *world, node string) {
	scriptClaim(ctx, t, w, node)
	agents, err := w.s.ListAgents(ctx, "s1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	now := w.clk.now(rand.New(rand.NewSource(3)))
	begin := w.log.begin()
	_, err = w.s.KillSubtree(ctx, "x", now)
	w.log.add(call{Kind: "kill", By: "client1", Agent: "x", At: now, Begin: begin, OK: err == nil, Code: code(err), Closes: subtreeOf(agents, "x")})
	if err != nil {
		t.Fatalf("kill: %v", err)
	}
	scriptRenew(ctx, t, w, node)
}

// closeByCommit: x is terminated, the node claims it, closes it with a
// step, and renews it.
func closeByCommit(ctx context.Context, t *testing.T, w *world, node string) {
	if _, err := w.s.TerminateSubtree(ctx, "x", w.clk.now(rand.New(rand.NewSource(3)))); err != nil {
		t.Fatalf("terminate: %v", err)
	}
	c := scriptClaim(ctx, t, w, node)
	st := domain.Step{Recorded: raw(`[{"close":1}]`), Done: true, Status: domain.AgentClosed}
	for _, m := range c.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	now := w.clk.now(rand.New(rand.NewSource(4)))
	begin := w.log.begin()
	err := w.s.CommitStep(ctx, domain.StepCommit{AgentID: "x", Epoch: c.Agent.Epoch, Step: 1, Node: node, Out: st}, now)
	w.log.add(call{Kind: "commit", By: node, Node: node, Agent: "x", Epoch: c.Agent.Epoch, Step: 1, At: now, Begin: begin, OK: err == nil, Code: code(err), Closed: true})
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	scriptRenew(ctx, t, w, node)
}
