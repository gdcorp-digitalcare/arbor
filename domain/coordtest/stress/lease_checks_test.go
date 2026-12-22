package stress

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// at is a time on the shared clock, in milliseconds past t0.
func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

// logOf is a world whose log holds calls, each call's Begin and End as
// given (the order the harness can state).
func logOf(calls ...call) *world { return &world{log: &callLog{calls: calls}} }

// The lease check reports a claim only when the store can be proven to
// have granted it while another node's lease stood. Each case is a
// recorded history and what the check must say of it.
func TestLeaseChecks(t *testing.T) {
	cases := []struct {
		name  string
		calls []call
		want  string // a substring of the one violation; "" for none
	}{{
		// the nightly run's seed 2077000256 (memory store): a client's claim
		// under node-a's name read its time after a stall, node-a's loop
		// renewed with a time read before it and the store applied the
		// renewal after the claim, so the lease ended at 32.000 and node-b's
		// claim at 32.217 was rightly granted
		name: "a renewal applied after the claim carries an older time",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1000), Begin: 1, End: 2, OK: true},
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 2, At: at(16198), Begin: 3, End: 4, OK: true},
			{Kind: "renew", Node: "node-a", At: at(2000), Begin: 5, End: 6, OK: true, Renewed: []string{"r2"}},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 3, At: at(32217), Begin: 7, End: 8, OK: true},
			{Kind: "release", Node: "node-a", Agent: "r2", Epoch: 2, At: at(32300), Begin: 9, End: 10, Code: "conflict.stale_epoch"},
		},
	}, {
		name: "a claim while the lease the claim gave stands",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(16198), Begin: 1, End: 2, OK: true},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(32217), Begin: 3, End: 4, OK: true},
		},
		want: "node-b claimed r2 (epoch 2) at 12:00:32.217 while node-a's lease (epoch 1) ran until at least 12:00:46.198",
	}, {
		name: "a claim while the lease a later renewal gave stands",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1000), Begin: 1, End: 2, OK: true},
			{Kind: "renew", Node: "node-a", At: at(20000), Begin: 3, End: 4, OK: true, Renewed: []string{"r2"}},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(40000), Begin: 5, End: 6, OK: true},
		},
		want: "ran until at least 12:00:50.000",
	}, {
		// a renewal that overlaps the claim may have been applied before it
		// (and been replaced) or after it: the earlier of the two is proven
		name: "a renewal overlapping the claim before it",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(16198), Begin: 2, End: 3, OK: true},
			{Kind: "renew", Node: "node-a", At: at(2000), Begin: 1, End: 4, OK: true, Renewed: []string{"r2"}},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(32217), Begin: 5, End: 6, OK: true},
		},
	}, {
		// a renewal still in flight when the second claim began may have
		// been applied before it: a possible shortening
		name: "a renewal overlapping the second claim",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(16198), Begin: 1, End: 2, OK: true},
			{Kind: "renew", Node: "node-a", At: at(2000), Begin: 3, End: 6, OK: true, Renewed: []string{"r2"}},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(32217), Begin: 4, End: 5, OK: true},
		},
	}, {
		// two renewals one after the other: the later replaces the earlier,
		// whichever carries the later time
		name: "the later of two renewals that do not overlap holds",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1000), Begin: 1, End: 2, OK: true},
			{Kind: "renew", Node: "node-a", At: at(2000), Begin: 3, End: 4, OK: true, Renewed: []string{"r2"}},
			{Kind: "renew", Node: "node-a", At: at(25000), Begin: 5, End: 6, OK: true, Renewed: []string{"r2"}},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(40000), Begin: 7, End: 8, OK: true},
		},
		want: "ran until at least 12:00:55.000",
	}, {
		name: "of two overlapping renewals the earlier expiry holds",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1000), Begin: 1, End: 2, OK: true},
			{Kind: "renew", Node: "node-a", At: at(25000), Begin: 3, End: 6, OK: true, Renewed: []string{"r2"}},
			{Kind: "renew", Node: "node-a", At: at(2000), Begin: 4, End: 5, OK: true, Renewed: []string{"r2"}},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(40000), Begin: 7, End: 8, OK: true},
		},
	}, {
		name: "a renewal that did not renew the agent sets nothing",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1000), Begin: 1, End: 2, OK: true},
			{Kind: "renew", Node: "node-a", At: at(2000), Begin: 3, End: 4, OK: true},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(20000), Begin: 5, End: 6, OK: true},
		},
		want: "ran until at least 12:00:31.000",
	}, {
		name: "a release lets the next claim in",
		calls: []call{
			{Kind: "claim", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1000), Begin: 1, End: 2, OK: true},
			{Kind: "release", Node: "node-a", Agent: "r2", Epoch: 1, At: at(1500), Begin: 3, End: 4, OK: true},
			{Kind: "claim", Node: "node-b", Agent: "r2", Epoch: 2, At: at(2000), Begin: 5, End: 6, OK: true},
		},
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := logOf(c.calls...).leaseChecks()
			if c.want == "" {
				if len(got) > 0 {
					t.Fatalf("a correct store's history was reported:\n%s", strings.Join(got, "\n"))
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], c.want) {
				t.Fatalf("want one violation with %q, got:\n%s", c.want, strings.Join(got, "\n"))
			}
		})
	}
}

// heldCase is a recorded history and what heldChecks must say of it.
type heldCase struct {
	name  string
	calls []call
	want  string // a substring of the one violation; "" for none
}

func runHeldCases(t *testing.T, cases []heldCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := logOf(c.calls...).heldChecks()
			if c.want == "" {
				if len(got) > 0 {
					t.Fatalf("a correct store's history was reported:\n%s", strings.Join(got, "\n"))
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], c.want) {
				t.Fatalf("want one violation with %q, got:\n%s", c.want, strings.Join(got, "\n"))
			}
		})
	}
}

// RenewHeld reports a renewal that renewed an actor the log proves its
// node did not hold, from the calls' order and epochs alone: the ten
// histories of a correct store it must pass (the times in them are left
// as they fall, since the rule reads none), and the ones it must report.
func TestRenewHeld(t *testing.T) {
	a, b := "node-a", "node-b"
	claim := func(node string, epoch int64, begin, end int64) call {
		return call{Kind: "claim", By: node, Node: node, Agent: "x", Epoch: epoch, At: at(int(begin) * 100), Begin: begin, End: end, OK: true}
	}
	renew := func(node string, begin, end int64, renewed ...string) call {
		return call{Kind: "renew", By: node, Node: node, At: at(int(begin) * 100), Begin: begin, End: end, OK: true, Renewed: renewed, Asked: []string{"x", "y"}}
	}
	release := func(node string, epoch int64, begin, end int64) call {
		return call{Kind: "release", By: node, Node: node, Agent: "x", Epoch: epoch, Begin: begin, End: end, OK: true}
	}
	asClient := func(c call) call { c.By = "client1"; return c }
	runHeldCases(t, []heldCase{
		{name: "1 a renewal after the node's own claim", calls: []call{claim(a, 1, 1, 2), renew(a, 3, 4, "x")}},
		{name: "2 a lapse is not a dispossession", calls: []call{claim(a, 1, 1, 2), {Kind: "renew", Node: a, At: at(90000), Begin: 3, End: 4, OK: true, Renewed: []string{"x"}}}},
		{name: "3 the node claimed it back at a higher epoch", calls: []call{claim(b, 1, 1, 2), claim(a, 2, 3, 4), renew(a, 5, 6, "x")}},
		{name: "4 the node's claim back overlaps the renewal", calls: []call{claim(b, 1, 1, 2), claim(a, 2, 3, 6), renew(a, 4, 5, "x")}},
		{name: "5 a client's claim and hand-back under the node's name, then the node's claim", calls: []call{claim(a, 1, 1, 2), asClient(claim(a, 2, 3, 4)), asClient(release(a, 2, 5, 6)), claim(a, 3, 7, 8), renew(a, 9, 10, "x")}},
		{name: "6 another node's claim overlaps the renewal", calls: []call{claim(a, 1, 1, 2), claim(b, 2, 3, 6), renew(a, 4, 5, "x")}},
		{name: "7 the renewal left it out", calls: []call{claim(b, 1, 1, 2), renew(a, 3, 4)}},
		{name: "8 of a mixed list the renewal kept only what the node holds", calls: []call{{Kind: "claim", Node: a, Agent: "y", Epoch: 1, Begin: 1, End: 2, OK: true}, claim(b, 1, 3, 4), renew(a, 5, 6, "y")}},
		{name: "9 the node's release overlaps the renewal", calls: []call{claim(a, 1, 1, 2), release(a, 1, 3, 6), renew(a, 4, 5, "x")}},
		{name: "10 a client's claim under the node's name, not handed back", calls: []call{claim(a, 1, 1, 2), asClient(claim(a, 2, 3, 4)), renew(a, 5, 6, "x")}},
		{name: "a close overlapping the renewal", calls: []call{claim(a, 1, 1, 2), {Kind: "commit", Node: a, Agent: "x", Epoch: 1, Step: 1, Begin: 3, End: 6, OK: true, Closed: true}, renew(a, 4, 5, "x")}},
		{name: "a close that was refused", calls: []call{claim(a, 1, 1, 2), {Kind: "commit", Node: a, Agent: "x", Epoch: 1, Step: 1, Begin: 3, End: 4, Code: "conflict.stale_epoch", Closed: true}, renew(a, 5, 6, "x")}},
		{name: "a kill overlapping the renewal", calls: []call{claim(a, 1, 1, 2), {Kind: "kill", By: "client1", Agent: "p", Closes: []string{"p", "x"}, Begin: 3, End: 6, OK: true}, renew(a, 4, 5, "x")}},
		{name: "a kill that was refused", calls: []call{claim(a, 1, 1, 2), {Kind: "kill", By: "client1", Agent: "p", Closes: []string{"p", "x"}, Begin: 3, End: 4, Code: "unavailable"}, renew(a, 5, 6, "x")}},
		{name: "a kill of a subtree that does not hold it", calls: []call{claim(a, 1, 1, 2), {Kind: "kill", By: "client1", Agent: "p", Closes: []string{"p", "y"}, Begin: 3, End: 4, OK: true}, renew(a, 5, 6, "x")}},
		{name: "a terminate only moves the subtree to closing", calls: []call{claim(a, 1, 1, 2), {Kind: "terminate", By: "client1", Agent: "x", Begin: 3, End: 4, OK: true}, renew(a, 5, 6, "x")}},
		{
			name:  "a kill of the actor returned first",
			calls: []call{claim(a, 1, 1, 2), {Kind: "kill", By: "client1", Agent: "x", Closes: []string{"x"}, Begin: 3, End: 4, OK: true}, renew(a, 5, 6, "x")},
			want:  "RenewHeld: node-a's renewal (calls 5-6) renewed x, but client1's kill of x (calls 3-4) closed it before the renewal began",
		},
		{
			name:  "a kill of its parent's subtree returned first",
			calls: []call{claim(a, 1, 1, 2), {Kind: "kill", By: "client1", Agent: "p", Closes: []string{"p", "x"}, Begin: 3, End: 4, OK: true}, renew(a, 5, 6, "x")},
			want:  "RenewHeld: node-a's renewal (calls 5-6) renewed x, but client1's kill of p (calls 3-4) closed it before the renewal began",
		},
		{
			name:  "another node's claim returned first and the node never claimed",
			calls: []call{claim(b, 1, 1, 2), renew(a, 3, 4, "x")},
			want:  "RenewHeld: node-a's renewal (calls 3-4) renewed x, but the claim of x at epoch 1 by node-b (calls 1-2) returned before it began",
		},
		{
			name:  "a release returned first",
			calls: []call{claim(a, 1, 1, 2), release(a, 1, 3, 4), renew(a, 5, 6, "x")},
			want:  "RenewHeld: node-a's renewal (calls 5-6) renewed x, but the release of x at epoch 1 by node-a (calls 3-4) returned before it began",
		},
		{
			name:  "the node's own claim is older than another node's",
			calls: []call{claim(a, 1, 1, 2), claim(b, 2, 3, 4), renew(a, 5, 6, "x")},
			want:  "the claim of x at epoch 2 by node-b (calls 3-4) returned before it began and no claim of x by node-a at a higher epoch",
		},
		{
			name:  "a closed actor renewed",
			calls: []call{claim(a, 1, 1, 2), {Kind: "commit", Node: a, Agent: "x", Epoch: 1, Step: 1, Begin: 3, End: 4, OK: true, Closed: true}, renew(a, 5, 6, "x")},
			want:  "RenewHeld: node-a's renewal (calls 5-6) renewed x, but node-a's commit (calls 3-4) closed it before the renewal began",
		},
	})
}

// ReleaseHeld reports a release the store accepted at an epoch a claim the
// log shows returned before it had already fenced; FencedCommit, the same
// of a commit, whoever made the claim. The overlapping histories are the
// ones they must pass: the claim may have come after.
func TestReleaseHeldAndFencedCommit(t *testing.T) {
	a, b := "node-a", "node-b"
	claim := func(by, node string, epoch int64, begin, end int64) call {
		return call{Kind: "claim", By: by, Node: node, Agent: "x", Epoch: epoch, Begin: begin, End: end, OK: true}
	}
	release := func(node string, epoch int64, begin, end int64, ok bool) call {
		c := call{Kind: "release", By: node, Node: node, Agent: "x", Epoch: epoch, Begin: begin, End: end, OK: ok}
		if !ok {
			c.Code = "conflict.stale_epoch"
		}
		return c
	}
	commit := func(node string, epoch int64, begin, end int64, ok bool) call {
		c := call{Kind: "commit", By: node, Node: node, Agent: "x", Epoch: epoch, Step: 1, Begin: begin, End: end, OK: ok}
		if !ok {
			c.Code = "conflict.stale_epoch"
		}
		return c
	}
	runHeldCases(t, []heldCase{
		{name: "a release at the current epoch", calls: []call{claim(a, a, 1, 1, 2), release(a, 1, 3, 4, true)}},
		{name: "a release overlapping the newer claim", calls: []call{claim(a, a, 1, 1, 2), claim(b, b, 2, 3, 6), release(a, 1, 4, 5, true)}},
		{name: "a release begun before the newer claim returned", calls: []call{claim(a, a, 1, 1, 2), claim(b, b, 2, 3, 5), release(a, 1, 4, 6, true)}},
		{name: "a stale release refused", calls: []call{claim(a, a, 1, 1, 2), claim(b, b, 2, 3, 4), release(a, 1, 5, 6, false)}},
		{name: "a release at the newer epoch", calls: []call{claim(a, a, 1, 1, 2), claim("client1", a, 2, 3, 4), release("client1", 2, 5, 6, true)}},
		{name: "a commit overlapping the newer claim", calls: []call{claim(a, a, 1, 1, 2), claim(b, b, 2, 3, 6), commit(a, 1, 4, 5, true)}},
		{name: "a commit overlapping its own node's newer claim", calls: []call{claim(a, a, 1, 1, 2), claim("client1", a, 2, 3, 6), commit(a, 1, 4, 5, true)}},
		{name: "a stale commit refused", calls: []call{claim(a, a, 1, 1, 2), claim(a, a, 2, 3, 4), commit(a, 1, 5, 6, false)}},
		{name: "a commit at the newer epoch", calls: []call{claim(a, a, 1, 1, 2), claim(a, a, 2, 3, 4), commit(a, 2, 5, 6, true)}},
		{
			name:  "a release accepted after another node's newer claim returned",
			calls: []call{claim(a, a, 1, 1, 2), claim(b, b, 2, 3, 4), release(a, 1, 5, 6, true)},
			want:  "ReleaseHeld: node-a's release of x at epoch 1 (calls 5-6) was accepted, but the claim of x at epoch 2 by node-b (calls 3-4) returned before it began",
		},
		{
			name:  "a release accepted after the node's own newer claim returned",
			calls: []call{claim(a, a, 1, 1, 2), claim(a, a, 3, 3, 4), release(a, 1, 5, 6, true)},
			want:  "ReleaseHeld: node-a's release of x at epoch 1 (calls 5-6) was accepted, but the claim of x at epoch 3 by node-a",
		},
		{
			name:  "a commit landed after another node's newer claim returned",
			calls: []call{claim(a, a, 1, 1, 2), claim(b, b, 2, 3, 4), commit(a, 1, 5, 6, true)},
			want:  "FencedCommit: node-a's commit of x at epoch 1 step 1 (calls 5-6) landed, but the claim of x at epoch 2 by node-b (calls 3-4) returned before it began",
		},
		{
			// leaseChecks's FencedCommit passes this one: epoch 1 was
			// node-a's own claim
			name:  "a commit landed after its own node's newer claim returned",
			calls: []call{claim(a, a, 1, 1, 2), claim("client1", a, 2, 3, 4), commit(a, 1, 5, 6, true)},
			want:  "FencedCommit: node-a's commit of x at epoch 1 step 1 (calls 5-6) landed, but the claim of x at epoch 2 by node-a (calls 3-4) returned before it began",
		},
	})
	// and the commit leaseChecks's own rule lets through
	if got := logOf(claim(a, a, 1, 1, 2), claim("client1", a, 2, 3, 4), commit(a, 1, 5, 6, true)).leaseChecks(); len(got) > 0 {
		t.Fatalf("leaseChecks reports the stale commit by the node that claimed the newer epoch (heldChecks is where it is caught): %q", got)
	}
}

// A concurrent failure writes its history to ARBOR_STRESS_OUT: the seed,
// the message, the calls of the agent it names with their times, epochs
// and expiries, and every call of the run; the report names the file and
// says the failure is replayed from it.
func TestAConcurrentFailureWritesItsHistory(t *testing.T) {
	w := logOf(
		call{Kind: "claim", By: "node-a", Node: "node-a", Agent: "r2", Epoch: 1, At: at(16198), Begin: 1, End: 2, OK: true},
		call{Kind: "renew", By: "node-b", Node: "node-b", At: at(17000), Begin: 3, End: 4, OK: true},
		call{Kind: "claim", By: "client1", Node: "node-b", Agent: "r2", Epoch: 2, At: at(32217), Begin: 5, End: 6, OK: true},
		call{Kind: "release", By: "client1", Node: "node-b", Agent: "r2", Epoch: 2, At: at(32300), Begin: 7, End: 8, OK: true},
		call{Kind: "commit", By: "node-a", Node: "node-a", Agent: "r2", Epoch: 1, Step: 1, At: at(32400), Begin: 9, End: 10, Code: "conflict.stale_epoch"},
	)
	got := w.leaseChecks()
	if len(got) != 1 {
		t.Fatalf("want the one violation, got %q", got)
	}
	files := map[string]string{}
	p := Process{
		Getenv:    func(k string) string { return map[string]string{"ARBOR_STRESS_OUT": "/out"}[k] },
		WriteFile: func(path string, b []byte) error { files[path] = string(b); return nil },
	}
	path := p.writeHistory("memory", 2077000256, got[0], w)
	if path != "/out/stress-memory-concurrent-seed2077000256.txt" {
		t.Fatalf("written to %q", path)
	}
	h := files[path]
	for _, want := range []string{
		fmt.Sprintf("stress (concurrent): memory failed on seed 2077000256 of generator %d\n", GeneratorVersion) + "LeaseExclusive: node-b claimed r2 (epoch 2) at 12:00:32.217 while node-a's lease (epoch 1) ran until at least 12:00:46.198",
		fmt.Sprintf("replayed from this history, not from the seed alone: ARBOR_STRESS_SEED=2077000256 (generator %d)", GeneratorVersion),
		"calls of r2:\n" +
			"       1-2      node-a   claim      node node-a r2 e1 at 12:00:16.198 expires 12:00:46.198 ok\n" +
			"       5-6      client1  claim      node node-b r2 e2 at 12:00:32.217 expires 12:01:02.217 ok\n" +
			"       7-8      client1  release    node node-b r2 e2 at 12:00:32.300 ok\n" +
			"       9-10     node-a   commit     node node-a r2 e1 s1 at 12:00:32.400 refused conflict.stale_epoch\n",
		"every call (5):\n",
		"       3-4      node-b   renew      node node-b at 12:00:17.000 expires 12:00:47.000 ok renewed []\n",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("the history lacks %q:\n%s", want, h)
		}
	}
}
