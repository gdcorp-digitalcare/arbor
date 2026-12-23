package stress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strings"
)

// GeneratorVersion is what a seed means: a seed names a run only together
// with the generator that made it, so every failure's replay line, a
// concurrent history's header and the line each stress test logs at its
// start say "seed N of generator V". Any change that alters what a seed
// produces bumps it, whatever the change was for (a new operation, a
// weight, a plan, a draw added to or taken from a worker's loop, the
// order of the draws); TestTheGeneratorIsPinned holds a table of
// fingerprints of what a few seeds produce (Fingerprints), and fails until
// the version is bumped and the table regenerated beside it (the test
// prints the new table when ARBOR_STRESS_PIN=print is set).
//
// Version 1 is main's generator before the branch stress-seed. That
// branch ships version 2, one bump for all of it: the sequential mode's
// weighting (directed.go), the advance and the import of an archive, the
// close step that subscribes, and the concurrent mode's node loop asking
// for renewals of actors it does not hold and for a zombie's fenced commit
// and release.
//
// Version 3: the session row an operation's result carries has its outcome
// (domain.Session.Outcome, written by the close), so the operations'
// hashes change; the workload of a seed is the same.
//
// Version 4: an actor's own close ends its subtree (K-5): the sequential
// mode's close plan no longer plans a terminate to an actor that closed
// itself with live descendants (there is none to terminate), a closing
// step now and then spawns beside the children it has, and the situations
// of the live descendants under a closing or closed actor are replaced by
// those of the cascade (cover.go).
//
// Version 5: an open turn waits its backoff (K-40): the model's claim and
// its candidates pass over a crashed turn before its not-before, and the
// drain moves the clock to it, so a seed's operations differ once a turn
// has crashed twice.
//
// Version 6: the situations K-6 names (cover.go): each illegal class made
// until the model has refused one (directed.go, refusal; a share of the
// ordinary draw), a subtree and a session cap reached, a root's report for
// the forest binding, a closing actor claimed for its closing step's
// subscription (and that subscription, once dead code behind the closing
// actor's early return, directed), a fork born closed taken before the
// archive of a session finished, the follower's first page of every
// session; so the draws of every seed differ.
//
// Version 7: the concurrent mode's clients kill a subtree now and then (a
// third of what were terminates) and log their kills and terminates (K-8),
// so a renewal of an actor a client closed is checked.
//
// Version 8: held calls (K-7, held.go): a step holds a call (the record in
// its state, a call_waiting entry, a timer for the timeout), an answer is
// posted, the step that takes an answer or a timeout clears the record and
// withdraws the timer, a kill closes an actor holding one, and an answer
// reaches it after; the directed operations and plans that make each, and
// the withdrawals of an ordinary step leave a call's timer alone, so the
// sequential mode's draws of every seed differ (the concurrent mode's
// workloads are the same).
//
// Version 9: the outside read's posted entry carries its message's id
// (OutsideEntry.MessageID), which the concurrent mode's fingerprints hash;
// what the generator draws is unchanged.
//
// Version 10: a step row carries its session step (TurnStep.SessionStep) and
// an actor row the session step that spawned it and its newest
// (Agent.SpawnedSessionStep, LastSessionStep), which the fingerprints hash;
// what the generator draws is unchanged.
//
// Version 11: the session row carries the partition an import came from
// (Session.OriginApp, OriginPartition), which the fingerprints hash; what the
// generator draws is unchanged.
//
// Version 12: a purge owes one more row, the purge-only call (session_purged,
// Module ""), which the fingerprints hash; what the generator draws is
// unchanged.
//
// Version 13: a fork re-keys a copied message's id when it names an actor
// (F-12), which the racer worker's fingerprint hashes (seeds 1 and 7 of the
// pinned table moved; the sequential run and every other worker did not).
// What the generator draws is unchanged: a seed of generator 12 replays on
// the commit before the one that made this version.
//
// Version 14: a binding row carries the position it was made at
// (Binding.Created, F-11) and a step row and an actor row carry a projection
// (TurnStep.Projection, Agent.InitialProjection, F-8), which the
// fingerprints hash: every entry of the pinned table moved, the sequential
// run and every worker of every seed.
// What the generator draws is unchanged: a seed of generator 13 replays on
// the commit before the one that made this version.
//
// Version 15: a step that closes actors by a terminate carries the note
// arbor.closed (domain.NoteClosed, K-11), and a store refuses a commit with
// no claim behind it (the model mirrors both), which the fingerprints hash
// through the step rows, so every entry of the pinned table moved (every seed,
// the sequential run and every worker; of the two changes the no-claim refusal moves only
// seed 7's archiver). The generator's own draws are unchanged: a seed of
// generator 14 replays on the commit before the one that made this version.
const GeneratorVersion = 15

// Fingerprint is what a seed produces, hashed: Sequential, the operations
// the sequential mode's generator makes against the model (the model as
// the store, so no store's behavior is in it), through its drain; and for
// the concurrent mode, each worker's workload: the workers take turns on
// the model in their order, a few of their iterations a turn (the
// archiver last, whole), and each one's hash is of the calls it logged and
// the state each of its turns left.
type Fingerprint struct {
	Seed       int64
	Ops        int
	Sequential string
	Concurrent map[string]string // by worker
}

// Fingerprints is the fingerprint of seed at ops operations (a worker's
// calls, in the concurrent mode).
func Fingerprints(seed int64, ops int) (Fingerprint, error) {
	ctx := context.Background()
	fp := Fingerprint{Seed: seed, Ops: ops, Concurrent: map[string]string{}}
	m := NewModel()
	g := NewGen(seed, m)
	g.Skip = skipped()
	seq := sha256.New()
	apply := func(op Op) {
		b, _ := json.Marshal(op)
		seq.Write(b)
		seq.Write([]byte{'\n'})
		g.Observe(op, Exec(ctx, m, op))
	}
	for i := 0; i < ops; i++ {
		apply(g.Next())
	}
	for op, ok := g.Drain(); ok; op, ok = g.Drain() {
		apply(op)
	}
	fp.Sequential = hex.EncodeToString(seq.Sum(nil))[:16]

	w, _, _, msg := newWorld(ctx, NewModel(), seed)
	if msg != "" {
		return fp, fmt.Errorf("stress: the fingerprint's world: %s", msg)
	}
	// the workers take turns, a few iterations each, so that each meets
	// what the others did (the nodes find work due; a turn starts a loop
	// afresh, so a node forgets what it held, as at a crash), and the
	// archiver ends its sessions last; each worker's hash is of the calls it logged and
	// the state each of its turns left
	logs := map[string]*strings.Builder{}
	turn := func(x worker, n int) error {
		x.run(ctx, n)
		b := logs[x.name]
		if b == nil {
			b = &strings.Builder{}
			logs[x.name] = b
		}
		w.log.mu.Lock()
		calls := w.log.calls
		w.log.calls = nil
		w.log.mu.Unlock()
		for _, c := range calls {
			b.WriteString(callLine(c))
		}
		w.errMu.Lock()
		for _, e := range w.errs {
			fmt.Fprintf(b, "error %s\n", e)
		}
		w.errs = nil
		w.errMu.Unlock()
		// and the state it left, so a worker that logs no call (the racer,
		// the module host) is seen by what it wrote
		state, err := w.stateNow(ctx, seed)
		if err != nil {
			return err
		}
		b.WriteString(state)
		return nil
	}
	const slice = 10
	ws := w.workers(seed)
	for done := 0; done < ops; done += slice {
		for _, x := range ws {
			if x.name == "archiver" {
				continue
			}
			if err := turn(x, min(slice, ops-done)); err != nil {
				return fp, err
			}
		}
	}
	for _, x := range ws {
		if x.name == "archiver" {
			if err := turn(x, ops); err != nil {
				return fp, err
			}
		}
	}
	for name, b := range logs {
		fp.Concurrent[name] = hash(b.String())
	}
	return fp, nil
}

// stateNow is the world's state as JSON, every session observed, the
// agents of an archived or purged one read as gone.
func (w *world) stateNow(ctx context.Context, seed int64) (string, error) {
	gone := map[string]string{}
	for _, sid := range w.ends.ids {
		if w.ends.of(sid) >= endArchived {
			for _, id := range w.ends.knownAgents(sid) {
				gone[id] = sid
			}
		}
	}
	snap, err := Observe(ctx, w.s, w.sessions(), gone, w.clk.now(rand.New(rand.NewSource(seed))))
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(snap)
	return string(b), err
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:16]
}

// GoString is the fingerprint as a line of the pinning test's table.
func (f Fingerprint) GoString() string {
	var keys []string
	for k := range f.Concurrent {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "{Seed: %d, Ops: %d, Sequential: %q, Concurrent: map[string]string{", f.Seed, f.Ops, f.Sequential)
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q: %q", k, f.Concurrent[k])
	}
	b.WriteString("}},")
	return b.String()
}
