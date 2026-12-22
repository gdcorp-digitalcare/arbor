package stress

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The concurrent mode: two nodes and three clients drive one store at once
// (and an archiver and a racer end some of its sessions under them:
// archive_race.go),
// on a shared clock every call moves forward (nobody waits for it, so calls
// interleave with their times out of order, as on real machines), each
// call logged with where it began and ended among all the others. At
// quiescence (the workers stopped, a scheduler drained every due actor)
// the invariants are checked on the store's state, and the lease and the
// fence on the log. Not per-operation equality: nobody can say which
// interleaving the store chose, only what every one of them must keep.

// clock is the shared clock: every reading moves it a little.
type clock struct{ ns atomic.Int64 }

func (c *clock) now(r *rand.Rand) time.Time {
	return t0.Add(time.Duration(c.ns.Add(int64(1+r.Intn(40)) * int64(time.Millisecond))))
}

func (c *clock) jump(d time.Duration) { c.ns.Add(int64(d)) }

// call is one logged store call.
type call struct {
	Kind       string
	By         string // the worker that made it: a node's loop (its name) or a client (client0..2)
	Node       string
	Agent      string
	Epoch      int64
	Step       int
	At         time.Time
	Begin, End int64
	OK         bool
	Code       string
	Renewed    []string
	Asked      []string // the agents a renewal named
	Closed     bool     // a commit that moved its agent to closed (an OK one closed it: closing to closed is the only way in)
	StartNow   []string // subscriptions this commit made that start now
	Closes     []string // a kill: the agents of the subtree it was asked to close (the ones not closed already were)
}

type callLog struct {
	mu    sync.Mutex
	seq   atomic.Int64
	calls []call
}

func (l *callLog) begin() int64 { return l.seq.Add(1) }

func (l *callLog) add(c call) {
	c.End = l.seq.Add(1)
	l.mu.Lock()
	l.calls = append(l.calls, c)
	l.mu.Unlock()
}

// Concurrent runs the concurrent mode on stores made by f, one run per
// seed: Budget.Ops calls per worker.
func Concurrent(t *testing.T, store string, f Factory, b Budget) {
	t.Helper()
	given := b
	b = b.Env()
	start := time.Now()
	t.Logf("stress %s (concurrent): generator %d, %d seeds from %d × %d calls per worker", store, GeneratorVersion, b.Seeds, b.First, b.Ops)
	stats, cover := Stats{}, Coverage{}
	for i := 0; i < b.Seeds; i++ {
		mine := Coverage{}
		fail := concurrentSeed(t, store, f, b.First+int64(i), b, stats, mine)
		cover.merge(mine)
		if fail != "" {
			t.Fatalf("%s\nthe situations of seed %d (cover.go):\n%s", fail, b.First+int64(i), mine.Table("concurrent"))
		}
	}
	t.Logf("stress %s (concurrent): %d seeds × %d calls per worker in %s\n%s\nsituations (cover.go):\n%s", store, b.Seeds, b.Ops, time.Since(start).Round(time.Millisecond), stats, cover.Table("concurrent"))
	checkCoverage(t, "concurrent", given, b, cover)
}

// ConcurrentSeed is one seed of the concurrent mode (b.Ops calls per
// worker, stats counting them; nil counts nothing): "" when it held, else
// the failure's report, its history written first (writeHistory) and named
// in the report.
func ConcurrentSeed(t testing.TB, store string, f Factory, seed int64, b Budget, stats Stats) string {
	return concurrentSeed(t, store, f, seed, b, stats, nil)
}

// concurrentSeed is ConcurrentSeed, its situations counted in cover (nil:
// none).
func concurrentSeed(t testing.TB, store string, f Factory, seed int64, b Budget, stats Stats, cover Coverage) string {
	if stats == nil {
		stats = Stats{}
	}
	msg, w := runConcurrent(t, f, seed, b.Ops, stats)
	if cover != nil {
		w.coverage(cover)
	}
	if msg == "" {
		return ""
	}
	path := b.Process.writeHistory(store, seed, msg, w)
	return fmt.Sprintf("stress (concurrent): %s failed on seed %d of generator %d: %s\nreplay: a concurrent failure is replayed from its history, not from the seed alone (ARBOR_STRESS_SEED=%d reproduces each worker's workload of generator %d, not the order the scheduler chose): %s", store, seed, GeneratorVersion, msg, seed, GeneratorVersion, path)
}

// writeHistory writes what the log says of a concurrent failure to
// ARBOR_STRESS_OUT (default: the temp dir), as stress-<store>-concurrent-
// seed<seed>.txt, and returns its path: the seed and the message, then
// every call of the agents the message names (a renewal among them when it
// renewed one), then every call of the run, each by where it began.
func (p Process) writeHistory(store string, seed int64, msg string, w *world) string {
	if p.WriteFile == nil {
		return "(not written: no files)"
	}
	dir := p.getenv("ARBOR_STRESS_OUT")
	if dir == "" && p.TempDir != nil {
		dir = p.TempDir()
	}
	path := filepath.Join(dir, fmt.Sprintf("stress-%s-concurrent-seed%d.txt", strings.ReplaceAll(store, "/", "_"), seed))
	if err := p.WriteFile(path, []byte(w.historyOf(store, seed, msg))); err != nil {
		return "(not written: " + err.Error() + ")"
	}
	return path
}

// historyOf is the text writeHistory writes.
func (w *world) historyOf(store string, seed int64, msg string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "stress (concurrent): %s failed on seed %d of generator %d\n%s\n\n", store, seed, GeneratorVersion, msg)
	fmt.Fprintf(&b, "A concurrent failure is replayed from this history, not from the seed alone: ARBOR_STRESS_SEED=%d (generator %d)\n", seed, GeneratorVersion)
	b.WriteString("reproduces each worker's workload, not the order the scheduler chose.\n")
	fmt.Fprintf(&b, "Each call: begin-end, its place among all the calls (a call that began after another returned came\n")
	fmt.Fprintf(&b, "after it; two whose spans cross overlap, in an order nobody knows); the worker that made it; the call;\n")
	fmt.Fprintf(&b, "the node it named; the agent, epoch and step; the time it passed (the shared clock, from %s) and, for a\n", t0.Format("15:04:05.000"))
	fmt.Fprintf(&b, "claim or a renewal, the expiry that time gives (+%s); the result.\n", TTL)
	if w == nil || w.log == nil {
		b.WriteString("\n(no calls: the run failed before its workers started)\n")
		return b.String()
	}
	w.log.mu.Lock()
	calls := slices.Clone(w.log.calls)
	w.log.mu.Unlock()
	sort.Slice(calls, func(i, j int) bool { return calls[i].Begin < calls[j].Begin })
	ids := map[string]bool{}
	for _, c := range calls {
		if c.Agent != "" {
			ids[c.Agent] = true
		}
	}
	var named []string
	for _, f := range strings.FieldsFunc(msg, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == '~')
	}) {
		f = strings.TrimRight(f, ".")
		if ids[f] && !slices.Contains(named, f) {
			named = append(named, f)
		}
	}
	for _, id := range named {
		fmt.Fprintf(&b, "\ncalls of %s:\n", id)
		for _, c := range calls {
			if c.Agent == id || slices.Contains(c.Renewed, id) {
				b.WriteString(callLine(c))
			}
		}
	}
	fmt.Fprintf(&b, "\nevery call (%d):\n", len(calls))
	for _, c := range calls {
		b.WriteString(callLine(c))
	}
	return b.String()
}

// callLine is one call of a history.
func callLine(c call) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  %6d-%-6d %-8s %-10s", c.Begin, c.End, c.By, c.Kind)
	if c.Node != "" {
		fmt.Fprintf(&b, " node %s", c.Node)
	}
	if c.Agent != "" {
		fmt.Fprintf(&b, " %s", c.Agent)
	}
	if c.Epoch != 0 {
		fmt.Fprintf(&b, " e%d", c.Epoch)
	}
	if c.Step != 0 {
		fmt.Fprintf(&b, " s%d", c.Step)
	}
	if !c.At.IsZero() {
		fmt.Fprintf(&b, " at %s", c.At.Format("15:04:05.000"))
	}
	if c.Kind == "claim" || c.Kind == "renew" {
		fmt.Fprintf(&b, " expires %s", c.At.Add(TTL).Format("15:04:05.000"))
	}
	if c.OK {
		b.WriteString(" ok")
	} else {
		b.WriteString(" refused")
		if c.Code != "" {
			b.WriteString(" " + c.Code)
		}
	}
	if c.Kind == "renew" {
		fmt.Fprintf(&b, " renewed %v", c.Renewed)
		if len(c.Asked) > 0 {
			fmt.Fprintf(&b, " of %v", c.Asked)
		}
	}
	if c.Closed {
		b.WriteString(" closing")
	}
	if len(c.StartNow) > 0 {
		fmt.Fprintf(&b, " starts now %v", c.StartNow)
	}
	if len(c.Closes) > 0 {
		fmt.Fprintf(&b, " closes %v", c.Closes)
	}
	b.WriteString("\n")
	return b.String()
}

type world struct {
	s     Store
	clk   *clock
	log   *callLog
	ids   atomic.Int64
	sesMu sync.Mutex
	ses   []string // every session of the world: the ones made at the start, then the forks
	ends  *ends
	// uses is the modules each session the archiver ends has its app use,
	// and acked the owed lifecycle calls the module host acknowledged
	// (session|module|call): LifecycleCallsOwedOrAcked's facts
	uses  map[string][]string
	ackMu sync.Mutex
	acked map[string]bool
	stop  atomic.Bool
	// archivedRefusals counts the writes refused because their session was
	// archived under them (tolerated; a coverage situation)
	archivedRefusals atomic.Int64
	// followedArchived counts the sessions archived that the follower had
	// read rows of before the archive, and so compared with it
	// (ArchiveIsWhatAFollowerRead)
	followedArchived atomic.Int64
	errMu            sync.Mutex
	errs             []string
}

func (w *world) id(prefix string) string { return fmt.Sprintf("%s%d", prefix, w.ids.Add(1)) }

// sessions is every session of the world so far.
func (w *world) sessions() []string {
	w.sesMu.Lock()
	defer w.sesMu.Unlock()
	return append([]string(nil), w.ses...)
}

func (w *world) addSession(id string) {
	w.sesMu.Lock()
	w.ses = append(w.ses, id)
	w.sesMu.Unlock()
}

// present is every session of the world not purged.
func (w *world) present() []string {
	var out []string
	for _, sid := range w.sessions() {
		if w.ends.of(sid) != endPurged {
			out = append(out, sid)
		}
	}
	return out
}

func (w *world) fail(format string, args ...any) {
	w.errMu.Lock()
	w.errs = append(w.errs, fmt.Sprintf(format, args...))
	w.errMu.Unlock()
}

// newWorld is a concurrent run's world on s, its sessions made from the
// seed: the source the run's own reads draw from after, and where each
// creation binding starts.
func newWorld(ctx context.Context, s Store, seed int64) (w *world, setup *rand.Rand, starts map[string]int64, msg string) {
	w = &world{s: s, clk: &clock{}, log: &callLog{}, ends: newEnds(), uses: map[string][]string{}, acked: map[string]bool{}}
	setup = rand.New(rand.NewSource(seed))
	g := NewGen(seed, NewModel())
	starts = map[string]int64{}
	for i := 0; i < MaxOpenSessions+endSessions; i++ {
		g.now = w.clk.now(setup)
		op := g.create()
		c := op.Create
		if err := w.s.CreateSession(ctx, c.Session, c.Roots, c.Boots, c.Bindings); err != nil {
			return w, setup, starts, "create: " + err.Error()
		}
		w.ses = append(w.ses, c.Session.ID)
		if i >= MaxOpenSessions {
			w.ends.ids = append(w.ends.ids, c.Session.ID)
			w.uses[c.Session.ID] = usesOf(c.Session)
		}
		w.ends.saw(c.Session.ID, c.Roots)
		// a creation binding that starts now starts after the creation's rows
		l, err := w.s.LedgerSince(ctx, c.Session.ID, 0, 0)
		if err != nil {
			return w, setup, starts, err.Error()
		}
		for _, bd := range c.Bindings {
			starts[bd.ID] = 0
			if bd.StartNow {
				starts[bd.ID] = l[len(l)-1].Pos
			}
		}
	}
	return w, setup, starts, ""
}

// worker is one of the concurrent mode's workers: run makes ops of its
// calls (its loop's iterations), drawing from the source its workload has
// (a function of the seed alone), which successive runs share.
type worker struct {
	name string
	run  func(ctx context.Context, ops int)
}

// workers are the concurrent mode's workers, by name.
func (w *world) workers(seed int64) []worker {
	var out []worker
	for i, n := range nodes {
		r := rand.New(rand.NewSource(seed*31 + int64(i)))
		out = append(out, worker{n, func(ctx context.Context, ops int) { w.node(ctx, n, r, ops) }})
	}
	for i := 0; i < 3; i++ {
		by, r := fmt.Sprintf("client%d", i), rand.New(rand.NewSource(seed*17+int64(i)))
		out = append(out, worker{by, func(ctx context.Context, ops int) { w.client(ctx, by, r, ops) }})
	}
	ra, rm, rr := rand.New(rand.NewSource(seed*19+1)), rand.New(rand.NewSource(seed*29+1)), rand.New(rand.NewSource(seed*23+1))
	return append(out,
		worker{"archiver", func(ctx context.Context, ops int) { w.archiver(ctx, ra, ops) }},
		worker{"module-host", func(ctx context.Context, ops int) { w.moduleHost(ctx, rm, ops) }},
		worker{"racer", func(ctx context.Context, ops int) { w.racer(ctx, rr, ops) }})
}

// work runs the workers all at once, ops calls each.
func (w *world) work(ctx context.Context, seed int64, ops int) {
	var wg sync.WaitGroup
	for _, x := range w.workers(seed) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x.run(ctx, ops)
		}()
	}
	wg.Wait()
}

func runConcurrent(t testing.TB, f Factory, seed int64, ops int, stats Stats) (msg string, w *world) {
	h := f(t)
	if h.Close != nil {
		defer h.Close()
	}
	ctx := context.Background()
	w, setup, starts, msg := newWorld(ctx, h.Store, seed)
	if msg != "" {
		return msg, w
	}
	fol := newFollower()
	stopFollow := make(chan struct{})
	followed := make(chan struct{})
	go func() {
		defer close(followed)
		fol.run(ctx, w.s, w.sessions(), func(sid string) bool { return w.ends.of(sid) == endPurged }, rand.New(rand.NewSource(seed*13)), stopFollow)
	}()
	w.work(ctx, seed, ops)
	close(stopFollow)
	<-followed
	for _, c := range w.log.calls {
		k := c.Kind + " ✓"
		if !c.OK {
			k = c.Kind + " ✗" + c.Code
		}
		stats[k]++
	}
	if len(w.errs) > 0 {
		// a worker's call the store refused unexpectedly ends the run, and
		// the log's checks, which need no quiescence, say first what the
		// log proves of it
		out := append(w.leaseChecks(), w.heldChecks()...)
		return strings.Join(clip(append(out, w.errs...), 12), "\n"), w
	}
	// quiescence: a scheduler drains every due actor, the clock past every
	// lease and timer
	if err := w.drain(ctx); err != "" {
		return "drain: " + err, w
	}
	now := w.clk.now(setup)
	// the agents of an archived or purged session read not_found
	gone := map[string]string{}
	for _, sid := range w.ends.ids {
		if w.ends.of(sid) >= endArchived {
			for _, id := range w.ends.knownAgents(sid) {
				gone[id] = sid
			}
		}
	}
	// the purged sessions read as gone (nil views), each with the modules
	// its app used: their session_deleted is owed or acknowledged
	purged := map[string][]string{}
	for _, sid := range w.ends.ids {
		if w.ends.of(sid) == endPurged && len(w.uses[sid]) > 0 {
			purged[sid] = w.uses[sid]
		}
	}
	snap, err := Observe(ctx, w.s, w.sessions(), gone, now)
	if err != nil {
		return "observe: " + err.Error(), w
	}
	facts := Facts{Starts: starts, Closed: map[string]int64{}, Acked: w.acked, Purged: purged}
	w.subscriptionStarts(snap, facts.Starts)
	var out []string
	for _, v := range Check(snap, facts) {
		out = append(out, v.Invariant+": "+v.Detail)
		if v.Invariant == "ParkHolds" {
			out = append(out, w.history(snap, strings.Fields(v.Detail)[0]))
		}
	}
	for _, v := range Quiescent(snap, now) {
		out = append(out, v.Invariant+": "+v.Detail)
	}
	out = append(out, w.leaseChecks()...)
	out = append(out, w.heldChecks()...)
	out = append(out, fol.checks(ctx, w.s, w.sessions(), w.ends)...)
	w.followedArchived.Store(int64(fol.archiveReads))
	out = append(out, w.archiveChecks(ctx)...)
	if len(out) > 0 {
		return strings.Join(clip(out, 12), "\n"), w
	}
	// teardown: every session gone, no row left; the archived ones last,
	// so that what they left in the tables is seen alone first
	var last []string
	for _, sid := range w.present() {
		if w.ends.of(sid) == endArchived {
			last = append(last, sid)
			continue
		}
		agents, err := w.s.ListAgents(ctx, sid)
		if err != nil {
			return err.Error(), w
		}
		for _, a := range agents {
			if a.Status != domain.AgentClosed {
				if _, err := w.s.KillSubtree(ctx, a.ID, now); err != nil {
					return "teardown kill: " + err.Error(), w
				}
			}
		}
		if ok, err := w.s.DeleteSession(ctx, sid); err != nil || !ok {
			return fmt.Sprintf("teardown delete %s: %v %v", sid, ok, err), w
		}
	}
	// the module host makes every call the ends owe: none is left (the
	// owed rows outlive their sessions, so the purges so far owe calls
	// before what the archived sessions left is looked at alone)
	if msg := ackOwed(ctx, w.s); msg != "" {
		return msg, w
	}
	if h.Rows != nil && len(last) > 0 {
		rows, err := h.Rows(ctx)
		if err != nil {
			return err.Error(), w
		}
		if out := archivedRows(rows, len(last)); len(out) > 0 {
			return strings.Join(out, "\n"), w
		}
	}
	for _, sid := range last {
		if ok, err := w.s.DeleteSession(ctx, sid); err != nil || !ok {
			return fmt.Sprintf("teardown purge %s: %v %v", sid, ok, err), w
		}
	}
	// and the calls the archived sessions' purges owe
	if msg := ackOwed(ctx, w.s); msg != "" {
		return msg, w
	}
	if h.Rows != nil {
		rows, err := h.Rows(ctx)
		if err != nil {
			return err.Error(), w
		}
		for table, n := range rows {
			if n > 0 {
				out = append(out, fmt.Sprintf("DeleteLeavesNoRow: %s keeps %d rows", table, n))
			}
		}
	}
	return strings.Join(out, "\n"), w
}

// subscriptionStarts are where the subscriptions the nodes made start: one
// that starts now, after the rows of the commit that made it (it may hear
// an entry written beside that commit, it must hear every one after); one
// with history, at 0. The spawn bindings and a child's own start before
// anything their source emits.
func (w *world) subscriptionStarts(snap *Snapshot, starts map[string]int64) {
	startNow := map[string]call{}
	for _, c := range w.log.calls {
		if c.Kind == "commit" && c.OK {
			for _, b := range c.StartNow {
				startNow[b] = c
			}
		}
	}
	for _, v := range views(snap) {
		if v.Session.ForkedFrom != nil {
			// a fork's bindings start where the fork put them: unknown
			// here, so they are checked for at-most-once only
			continue
		}
		for _, bd := range v.Bindings {
			if _, set := starts[bd.ID]; set || bd.Target.Actor == "" {
				continue
			}
			c, ok := startNow[bd.ID]
			if !ok {
				starts[bd.ID] = 0
				continue
			}
			var last int64
			for _, e := range v.Own[c.Agent] {
				if e.Epoch == c.Epoch && e.Step == c.Step && e.Pos > last {
					last = e.Pos
				}
			}
			starts[bd.ID] = last
		}
	}
}

// node is one node's loop: claim what is due, run a short turn on each
// claim (as the runtime would: a parked agent is released untouched), and
// sometimes misbehave: stall past its lease and commit anyway, crash
// without releasing, renew late. A renewal names, half the time, one or
// two of the actors the node itself released (gone: the store accepted
// the release, and the node has not claimed the actor since), and always
// one it closed if it closed any (closed: the store accepted the commit
// that closed it), so that on
// every seed the store is asked to renew actors the log proves the node
// does not hold (RenewHeld), and must leave them out; the call logs the
// list it asked for beside the list it got. The choice is drawn from the
// node's own source, so each worker's workload stays its seed's.
func (w *world) node(ctx context.Context, node string, r *rand.Rand, ops int) {
	type held struct {
		epoch int64
		step  int
		agent domain.Agent
		due   []domain.Message
	}
	mine := map[string]*held{}
	gone, closed := map[string]bool{}, map[string]bool{}
	let := func(id string, epoch int64) {
		if w.release(ctx, node, node, id, epoch, r) {
			gone[id] = true
		}
	}
	for i := 0; i < ops; i++ {
		switch x := r.Intn(100); {
		case x < 30 || len(mine) == 0:
			now := w.clk.now(r)
			begin := w.log.begin()
			claims, err := w.s.ClaimDue(ctx, node, TTL, 1+r.Intn(3), now)
			if err != nil {
				w.log.add(call{Kind: "claimdue", By: node, Node: node, At: now, Begin: begin, Code: code(err)})
				continue
			}
			if len(claims) == 0 {
				w.log.add(call{Kind: "claimdue", By: node, Node: node, At: now, Begin: begin, OK: true}) // nothing due (a claim attempt: coverage)
			}
			for _, c := range claims {
				w.log.add(call{Kind: "claim", By: node, Node: node, Agent: c.Agent.ID, Epoch: c.Agent.Epoch, At: now, Begin: begin, OK: true})
				mine[c.Agent.ID] = &held{epoch: c.Agent.Epoch, step: 1, agent: c.Agent, due: c.Due}
				delete(gone, c.Agent.ID)
			}
		case x < 75:
			id := pickKey(r, mine)
			h := mine[id]
			if domain.ParkHolds(h.agent, h.due) && h.step == 1 {
				let(id, h.epoch)
				delete(mine, id)
				continue
			}
			c, ok := w.stepFor(ctx, r, h.agent, h.epoch, h.step, h.due, node)
			if !ok {
				// a stop parked it mid-turn: the crossing commit was the
				// cut, nothing more is written, and the node lets go
				let(id, h.epoch)
				delete(mine, id)
				continue
			}
			now := w.clk.now(r)
			begin := w.log.begin()
			err := w.s.CommitStep(ctx, c, now)
			var subs []string
			for _, b := range c.Out.Subscribe {
				if b.StartNow {
					subs = append(subs, b.ID)
				}
			}
			w.log.add(call{Kind: "commit", By: node, Node: node, Agent: id, Epoch: h.epoch, Step: h.step, At: now, Begin: begin, OK: err == nil, Code: code(err), StartNow: subs, Closed: c.Out.Status == domain.AgentClosed})
			switch {
			case err == nil:
				w.ends.wrote(h.agent.SessionID, keyStep(id, h.epoch, h.step))
				h.step++
				h.due = nil
				if c.Out.Done {
					if r.Intn(4) > 0 {
						let(id, h.epoch)
					}
					if c.Out.Status == domain.AgentClosed {
						closed[id] = true // closed by this commit: never renewed again
					}
					delete(mine, id)
				}
			case domain.HasCode(err, domain.CodeStaleEpoch), domain.HasCode(err, domain.CodeAgentClosed), domain.HasCode(err, domain.CodeTurnFinal),
				domain.HasCode(err, domain.CodeInvalidTransition): // a terminate moved it on since the node looked
				delete(mine, id)
			case domain.HasCode(err, "conflict.store_retry"), domain.HasCode(err, "unavailable"):
			case w.tolerated(h.agent.SessionID, err): // its session was archived or purged under it
				delete(mine, id)
			default:
				w.fail("%s's commit of %s e%d s%d was refused: %v\n%s", node, id, h.epoch, h.step, err, commitString(c, now))
				delete(mine, id)
			}
		case x < 82:
			ids := sortedHeld(mine)
			if len(gone) > 0 && r.Intn(2) == 0 {
				for n := 1 + r.Intn(2); n > 0; n-- {
					if id := pickKey(r, gone); !slices.Contains(ids, id) {
						ids = append(ids, id)
					}
				}
			}
			if len(closed) > 0 {
				if id := pickKey(r, closed); !slices.Contains(ids, id) {
					ids = append(ids, id)
				}
			}
			now := w.clk.now(r)
			begin := w.log.begin()
			got, err := w.s.RenewLeases(ctx, node, ids, TTL, now)
			w.log.add(call{Kind: "renew", By: node, Node: node, At: now, Begin: begin, OK: err == nil, Renewed: got, Asked: ids, Code: code(err)})
		case x < 87:
			// stall: the lease runs out while this node still thinks it holds
			w.clk.jump(TTL / 2)
		case x < 90:
			// crash: everything held is forgotten, nothing released
			mine = map[string]*held{}
		case x < 92:
			id := pickKey(r, mine)
			let(id, mine[id].epoch)
			delete(mine, id)
		default:
			// a zombie: the actor is claimed again, over the node's lease
			// under the node's own name (a restart that kept it) or, half
			// the time, once the node released it, under the other node's
			// through a front door that hands it straight back; the node
			// then commits and releases under the epoch it held, which the
			// new claim fenced, and a correct store refuses both
			// (FencedCommit, ReleaseHeld)
			id := pickKey(r, mine)
			h := mine[id]
			as := node
			if r.Intn(2) == 0 {
				as = nodes[(slices.Index(nodes, node)+1)%len(nodes)]
				let(id, h.epoch)
			}
			now := w.clk.now(r)
			begin := w.log.begin()
			c, won, err := w.s.ClaimAgent(ctx, id, as, TTL, now)
			if err != nil || !won {
				w.log.add(call{Kind: "claimagent", By: node, Node: as, Agent: id, At: now, Begin: begin, Code: code(err)})
				continue
			}
			w.log.add(call{Kind: "claim", By: node, Node: as, Agent: id, Epoch: c.Agent.Epoch, At: now, Begin: begin, OK: true})
			if sc, ok := w.stepFor(ctx, r, h.agent, h.epoch, h.step, h.due, node); ok {
				now := w.clk.now(r)
				begin := w.log.begin()
				err := w.s.CommitStep(ctx, sc, now)
				w.log.add(call{Kind: "commit", By: node, Node: node, Agent: id, Epoch: h.epoch, Step: h.step, At: now, Begin: begin, OK: err == nil, Code: code(err), Closed: sc.Out.Status == domain.AgentClosed})
			}
			w.release(ctx, node, node, id, h.epoch, r)
			if as == node {
				mine[id] = &held{epoch: c.Agent.Epoch, step: 1, agent: c.Agent, due: c.Due}
				continue
			}
			if w.release(ctx, node, as, id, c.Agent.Epoch, r) {
				gone[id] = true // the other node's release: this node holds it no more
			}
			delete(mine, id)
		}
	}
}

// subtreeOf is id and every agent of agents below it.
func subtreeOf(agents []domain.Agent, id string) []string {
	out := []string{id}
	for i := 0; i < len(out); i++ {
		for _, a := range agents {
			if a.ParentID == out[i] && !slices.Contains(out, a.ID) {
				out = append(out, a.ID)
			}
		}
	}
	return out
}

// release is a logged ReleaseLease; ok when the store accepted it.
func (w *world) release(ctx context.Context, by, node, id string, epoch int64, r *rand.Rand) (ok bool) {
	now := w.clk.now(r)
	begin := w.log.begin()
	err := w.s.ReleaseLease(ctx, id, epoch)
	w.log.add(call{Kind: "release", By: by, Node: node, Agent: id, Epoch: epoch, At: now, Begin: begin, OK: err == nil, Code: code(err)})
	return err == nil
}

func pickKey[V any](r *rand.Rand, m map[string]V) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys[r.Intn(len(keys))]
}

func sortedHeld[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// stepFor is a legal step of a, as its node knows it: the batch it was
// handed, its children from the store; ok is false when a cap's stop
// parked a mid-turn (its crossing commit is the turn's last).
func (w *world) stepFor(ctx context.Context, r *rand.Rand, a domain.Agent, epoch int64, step int, due []domain.Message, node string) (domain.StepCommit, bool) {
	c := domain.StepCommit{AgentID: a.ID, Epoch: epoch, Step: step, Node: node}
	st := domain.Step{Recorded: raw(`[{"c":%d}]`, r.Intn(1000))}
	for _, m := range due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	agents, _ := w.s.ListAgents(ctx, a.SessionID)
	var kids []domain.Agent
	var self domain.Agent = a
	for _, x := range agents {
		if x.ParentID == a.ID {
			kids = append(kids, x)
		}
		if x.ID == a.ID {
			self = x
		}
	}
	terminated := false
	for _, m := range due {
		if m.Kind == domain.KindTerminate {
			terminated = true
		}
	}
	switch {
	case self.Status == domain.AgentParked && step > 1:
		return c, false
	case self.Status == domain.AgentParked:
		var unparks []int64
		for _, m := range due {
			if m.Kind == domain.KindUnpark {
				unparks = append(unparks, m.Seq)
			}
		}
		st.Consumed = unparks
		if len(unparks) > 0 && step == 1 {
			st.Status = domain.AgentRunning
		}
		st.Done = true
		c.Out = st
		return c, true
	case self.Status == domain.AgentClosing || terminated && self.Status == domain.AgentClosing:
		st.Status, st.Done = domain.AgentClosed, true
		c.Out = st
		return c, true
	case self.Status == domain.AgentInitializing:
		st.Status = domain.AgentRunning
	}
	now := w.clk.now(r)
	for n := r.Intn(4); n > 0; n-- {
		switch x := r.Intn(100); {
		case x < 15:
			st.Send = append(st.Send, domain.Send{To: domain.Address(a.ID), Type: string(domain.KindWake), Body: raw(`{}`), At: now.Add(time.Duration(1+r.Intn(10)) * time.Second)})
		case x < 25 && a.ParentID != "":
			st.Send = append(st.Send, domain.Send{To: domain.Address(a.ParentID), Type: string(domain.KindPeerMsg), Body: raw(`{"up":1}`)})
		case x < 35 && len(kids) > 0:
			st.Send = append(st.Send, domain.Send{To: domain.Address(kids[r.Intn(len(kids))].ID), Type: string(domain.KindPeerMsg), Body: raw(`{"down":1}`)})
		case x < 60:
			s := domain.Send{To: domain.ToOutside, Type: pickOf(r, "reply", "note", "report", string(domain.KindChildReport)), Body: raw(`{"say":%d}`, r.Intn(1e6))}
			s.For = pickOf(r, domain.ForAll, domain.ForParticipant("p1"), domain.ForRole("gm"), domain.ForNone)
			st.Send = append(st.Send, s)
		case x < 75:
			st.Send = append(st.Send, domain.Send{To: domain.ToNoOne, Type: pickOf(r, "note", "report"), Body: raw(`{"fact":%d}`, r.Intn(1e6))})
		case x < 88 && len(agents) < MaxActors && domain.DepthOf(a.Path) < MaxDepth:
			id := w.id("c")
			child := domain.Agent{ID: id, DefinitionURN: App + ":kid:1", State: raw(`{}`), CreatedAt: now, MaxLifetimeAt: now.Add(10 * time.Minute)}
			if r.Intn(3) == 0 {
				child.Caps = []domain.Cap{{Counter: "money", Scope: domain.CapSubtree, Thresholds: []domain.Threshold{{At: int64(20 + r.Intn(60)), Action: domain.CapNotify}, {At: int64(80 + r.Intn(100)), Action: domain.CapStop}}}}
			}
			st.Send = append(st.Send, domain.SpawnSend(child, domain.Message{ID: w.id("boot"), Kind: domain.KindBoot, Payload: raw(`{}`)}))
		case x < 92 && len(kids) > 0:
			st.Send = append(st.Send, domain.TerminateSend(kids[r.Intn(len(kids))].ID))
		}
	}
	if r.Intn(8) == 0 && len(kids) > 0 {
		st.Subscribe = []domain.Binding{{ID: w.id("sub"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: kids[r.Intn(len(kids))].ID, Descendants: r.Intn(2) == 0},
			Types: []string{pickOf(r, "reply", "note", "report")}, Target: domain.BindingTarget{Actor: a.ID}, Made: domain.MadeByBehavior, StartNow: r.Intn(2) == 0}}
	}
	if r.Intn(2) == 0 {
		st.Meter = domain.Meter{"money": int64(1 + r.Intn(30))}
	}
	if r.Intn(6) == 0 {
		st.Labels = map[string]string{"phase": pickOf(r, "a", "b")}
	}
	st.State = raw(`{"n":%d}`, r.Intn(100))
	st.Done = r.Intn(2) == 0
	c.Out = st
	return c, true
}

func pickOf[T any](r *rand.Rand, xs ...T) T { return xs[r.Intn(len(xs))] }

// client is one client's loop: post messages, take part, record facts,
// pump the stream, end a subtree, and try to claim (a front door opening
// an actor on its own).
func (w *world) client(ctx context.Context, by string, r *rand.Rand, ops int) {
	for i := 0; i < ops; i++ {
		all := w.sessions()
		sid := all[r.Intn(len(all))]
		agents, err := w.s.ListAgents(ctx, sid)
		if err == nil {
			w.ends.saw(sid, agents)
		}
		if len(agents) == 0 {
			// an archived or purged session reads no agents: write to the
			// ones it had
			for _, id := range w.ends.knownAgents(sid) {
				agents = append(agents, domain.Agent{ID: id, SessionID: sid})
			}
		}
		if len(agents) == 0 {
			continue
		}
		a := agents[r.Intn(len(agents))]
		now := w.clk.now(r)
		switch x := r.Intn(100); {
		case x < 45:
			kind := pickOf(r, domain.KindUserMsg, domain.KindClientEvent, domain.KindUnpark)
			at := now
			if r.Intn(5) == 0 {
				at = now.Add(time.Duration(1+r.Intn(10)) * time.Second)
			}
			seq, _, err := w.s.InsertMessage(ctx, domain.Message{ID: w.id("m"), SessionID: sid, ToAgent: a.ID, Kind: kind, Payload: raw(`{"t":%d}`, r.Intn(1e6)), DeliverAt: at, CreatedAt: now}, now)
			if err == nil {
				w.ends.wrote(sid, keyMessage(seq))
			}
			if err != nil && !domain.HasCode(err, "conflict") && !w.tolerated(sid, err) {
				w.fail("post to %s: %v", a.ID, err)
			}
		case x < 55:
			p := domain.Participant{Role: pickOf(r, "player", "gm"), Subject: w.id("u"), Audience: domain.AudienceCustomer, JoinedAt: now}
			_, err := w.s.JoinParticipant(ctx, sid, p, 0)
			if err == nil {
				w.ends.wrote(sid, keyJoined(p.Subject))
			}
			if err != nil && !domain.HasCode(err, "conflict") && !w.tolerated(sid, err) {
				w.fail("join %s: %v", sid, err)
			}
		case x < 60:
			if ses, err := w.s.GetSession(ctx, sid); err == nil && len(ses.Participants) > 0 {
				p := ses.Participants[r.Intn(len(ses.Participants))]
				if _, err := w.s.LeaveParticipant(ctx, sid, p.ID, now); err != nil && !w.tolerated(sid, err) {
					w.fail("leave %s %s: %v", sid, p.ID, err)
				}
			}
		case x < 70:
			if err := w.appendFact(ctx, r, sid, a.ID); err != nil && !w.tolerated(sid, err) {
				w.fail("append to %s: %v", sid, err)
			}
		case x < 80:
			es, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: sid, Limit: 5})
			if err != nil {
				if !w.tolerated(sid, err) {
					w.fail("backlog: %v", err)
				}
				continue
			}
			for _, e := range es {
				if err := w.s.MarkDelivered(ctx, e.Binding, e.Pos, now); err != nil && !w.tolerated(sid, err) {
					w.fail("mark %s %d: %v", e.Binding, e.Pos, err)
				}
			}
		case x < 83:
			if a.ParentID != "" && x == 82 {
				// a kill closes the subtree at once, no final turn: a renewal
				// that begins after it returned and keeps one of its actors is
				// the store renewing a closed actor (heldChecks)
				subtree := subtreeOf(agents, a.ID)
				begin := w.log.begin()
				_, err := w.s.KillSubtree(ctx, a.ID, now)
				w.log.add(call{Kind: "kill", By: by, Agent: a.ID, At: now, Begin: begin, OK: err == nil, Code: code(err), Closes: subtree})
				if err != nil && !w.tolerated(sid, err) {
					w.fail("kill %s: %v", a.ID, err)
				}
			} else if a.ParentID != "" {
				// a terminate moves the subtree to closing: the actors run a
				// last turn and may be claimed and renewed meanwhile, so the
				// call is logged for the history and no check reads it
				begin := w.log.begin()
				_, err := w.s.TerminateSubtree(ctx, a.ID, now)
				w.log.add(call{Kind: "terminate", By: by, Agent: a.ID, At: now, Begin: begin, OK: err == nil, Code: code(err)})
				if err != nil && !w.tolerated(sid, err) {
					w.fail("terminate %s: %v", a.ID, err)
				}
			}
		default:
			node := nodes[r.Intn(len(nodes))]
			begin := w.log.begin()
			c, won, err := w.s.ClaimAgent(ctx, a.ID, node, TTL, now)
			if err != nil {
				w.log.add(call{Kind: "claimagent", By: by, Node: node, Agent: a.ID, At: now, Begin: begin, Code: code(err)})
				continue
			}
			if !won {
				w.log.add(call{Kind: "claimagent", By: by, Node: node, Agent: a.ID, At: now, Begin: begin}) // lost (a claim attempt: coverage)
			}
			if won {
				w.log.add(call{Kind: "claim", By: by, Node: node, Agent: a.ID, Epoch: c.Agent.Epoch, At: now, Begin: begin, OK: true})
				// a front door that won it hands it straight back
				w.release(ctx, by, node, a.ID, c.Agent.Epoch, r)
			}
		}
	}
}

// drain is the scheduler at quiescence: past every lease, claim every due
// actor and step it once to the end of its turn, until nothing is due and
// no timer is pending (bounded).
func (w *world) drain(ctx context.Context) string {
	r := rand.New(rand.NewSource(1))
	w.clk.jump(TTL + time.Second)
	jumped := false
	for round := 0; round < 400; round++ {
		now := w.clk.now(r)
		claims, err := w.s.ClaimDue(ctx, DrainNode, TTL, 0, now)
		if err != nil {
			return err.Error()
		}
		if len(claims) == 0 {
			next, err := w.nextTimer(ctx, now)
			if err != nil {
				return err.Error()
			}
			if next.IsZero() {
				// an open turn may still wait its backoff: one jump past the
				// longest (domain.OpenTurnBackoff) ends every wait
				if !jumped {
					jumped = true
					w.clk.jump(domain.OpenTurnBackoff(1<<10) + time.Millisecond)
					continue
				}
				return ""
			}
			w.clk.jump(next.Sub(now) + time.Millisecond)
			continue
		}
		jumped = false
		for _, c := range claims {
			st := domain.Step{Recorded: raw(`[{"drain":1}]`), Done: true}
			switch c.Agent.Status {
			case domain.AgentParked:
				for _, m := range c.Due {
					if m.Kind == domain.KindUnpark {
						st.Consumed = append(st.Consumed, m.Seq)
					}
				}
				if len(st.Consumed) > 0 {
					st.Status = domain.AgentRunning
				}
			case domain.AgentInitializing:
				st.Status = domain.AgentRunning
				fallthrough
			default:
				for _, m := range c.Due {
					st.Consumed = append(st.Consumed, m.Seq)
				}
				if c.Agent.Status == domain.AgentClosing {
					st.Status = domain.AgentClosed
				}
			}
			if err := w.s.CommitStep(ctx, domain.StepCommit{AgentID: c.Agent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: DrainNode, Out: st}, now); err != nil {
				return fmt.Sprintf("commit %s: %v", c.Agent.ID, err)
			}
			if err := w.s.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch); err != nil && !domain.HasCode(err, domain.CodeStaleEpoch) {
				return fmt.Sprintf("release %s: %v", c.Agent.ID, err)
			}
		}
	}
	return "the drain did not come to rest in 400 rounds"
}

// nextTimer is the earliest pending message to a live agent that is not
// yet due.
func (w *world) nextTimer(ctx context.Context, now time.Time) (time.Time, error) {
	var best time.Time
	for _, sid := range w.present() {
		agents, err := w.s.ListAgents(ctx, sid)
		if err != nil {
			return best, err
		}
		for _, a := range agents {
			if a.Status == domain.AgentClosed {
				continue
			}
			ms, err := w.s.PeekDue(ctx, a.ID, now.Add(time.Hour))
			if err != nil {
				return best, err
			}
			for _, m := range ms {
				if m.DeliverAt.After(now) && (best.IsZero() || m.DeliverAt.Before(best)) {
					best = m.DeliverAt
				}
			}
		}
	}
	return best, nil
}

// leaseChecks are the lease and the fence, over the log: at most one node
// holds an agent's lease at any instant (a claim by another node lands
// only once the previous holder's lease has run out, or was released), and
// a commit lands only at its own claim's epoch.
//
// The store holds what the last call it applied set (now + ttl), and a
// renewal can carry an older time than the claim before it, so the lease a
// claim found is not the latest expiry any call would give. The log says
// only where each call began and returned, so the check takes the lease
// the store can be proven to hold: of two calls that do not overlap (one
// returned before the other began), the later applied replaces the
// earlier; of two calls that overlap, the earlier expiry is what the store
// can be proven to hold; renewals overlapping the second node's claim
// count as possible shortenings. The runtime reasons the same way
// (runtime/leases.go, where a renewal returns: the node cannot know which
// call the store applied last, so it trusts the earlier expiry). A claim
// is reported only when the store can be proven to have granted it while
// another node's lease stood.
func (w *world) leaseChecks() []string {
	var out []string
	claims := map[string][]call{}
	byEpoch := map[string]call{}
	for _, c := range w.log.calls {
		if c.Kind == "claim" {
			claims[c.Agent] = append(claims[c.Agent], c)
			k := fmt.Sprintf("%s/%d", c.Agent, c.Epoch)
			if prev, dup := byEpoch[k]; dup {
				out = append(out, fmt.Sprintf("LeaseExclusive: %s and %s both claimed %s at epoch %d", prev.Node, c.Node, c.Agent, c.Epoch))
			}
			byEpoch[k] = c
		}
	}
	for _, c := range w.log.calls {
		if c.Kind != "commit" || !c.OK {
			continue
		}
		cl, ok := byEpoch[fmt.Sprintf("%s/%d", c.Agent, c.Epoch)]
		if !ok || cl.Node != c.Node {
			out = append(out, fmt.Sprintf("FencedCommit: %s's commit of %s at epoch %d landed, but that epoch was %s's claim", c.Node, c.Agent, c.Epoch, cl.Node))
		}
	}
	for agent, cs := range claims {
		sort.Slice(cs, func(i, j int) bool { return cs[i].Epoch < cs[j].Epoch })
		for i := 1; i < len(cs); i++ {
			a, b := cs[i-1], cs[i]
			if a.Node == b.Node || b.Epoch != a.Epoch+1 {
				continue
			}
			released := false
			// the calls that may have set the lease b found: a's claim, and
			// every renewal of the agent by a's node the store may have
			// applied after it and before b
			setters := []call{a}
			for _, c := range w.log.calls {
				switch {
				case c.Kind == "release" && c.Agent == agent && c.Epoch == a.Epoch && c.OK:
					released = true // before b or overlapping it: no claim on it either way
				case c.Kind == "renew" && c.Node == a.Node && c.OK && slices.Contains(c.Renewed, agent) && c.End > a.Begin && c.Begin < b.End:
					setters = append(setters, c)
				}
			}
			if released {
				continue
			}
			expiry, by, ok := provenExpiry(setters, a, b)
			if ok && b.At.Before(expiry) {
				out = append(out, fmt.Sprintf("LeaseExclusive: %s claimed %s (epoch %d) at %s while %s's lease (epoch %d) ran until at least %s (as the %s of calls %d-%d set it)", b.Node, agent, b.Epoch,
					b.At.Format("15:04:05.000"), a.Node, a.Epoch, expiry.Format("15:04:05.000"), by.Kind, by.Begin, by.End))
			}
		}
	}
	return out
}

// heldChecks are what a node may do only while it holds an actor's lease
// (renew it, release it, commit under it), over the log, each stated from
// the order of the calls and their epochs alone, never from their times.
//
// RenewHeld: a renewal by node N whose result lists agent x as renewed is
// a violation when both hold: (1) an OK claim of x by another node, or an
// OK release of x, returned before the renewal began; and (2) no OK claim
// of x by N, at an epoch higher than the epoch of the claim or release in
// (1), began before the renewal returned. Why a correct store is never
// reported: every store renews only where the holder is the renewing node
// and the agent is not closed, and accepts a release only at the current
// epoch. The call in (1) returned before the renewal began, so the store
// applied it first, and right after it the holder of x was another node
// (a claim) or nobody (a release, at the epoch that was then current).
// Only a claim makes N the holder again, and every claim raises the epoch,
// so after (1) N holds x again only through a later claim of its own at an
// epoch higher than (1)'s, which the store applied before the renewal and
// so began before the renewal returned: it is in the log, and (2) keeps
// the rule silent. And a renewal that lists x after an OK commit of x that
// closed it returned before the renewal began is a violation too (a closed
// actor never opens again, and no store renews one); so is one that lists x
// after an OK kill (a client's KillSubtree) of a subtree holding x returned
// before it began: the kill closes every actor of the subtree not closed
// already, so x was closed when the call returned (a terminate, which only
// moves the subtree to closing, is logged and read by no check).
//
// ReleaseHeld: an OK release of x at epoch e is a violation when a claim
// of x at an epoch higher than e returned before the release began: the
// store applied that claim first, epochs never go down, so e was not x's
// current epoch when the store applied the release, and every store
// accepts a release only at the current epoch.
//
// FencedCommit (completing leaseChecks's, which asks only that a commit's
// epoch was its own node's claim): an OK commit of x under epoch e is a
// violation when a claim of x at an epoch higher than e returned before
// the commit began, whoever made that claim, the committing node itself
// included (a stale commit by the node that claimed the newer epoch passes
// leaseChecks's rule): by the same argument e was not x's current epoch
// when the store applied the commit, and every store commits only at it.
// These two read only claims that are in the log, so they rest on less
// than RenewHeld: a logged OK claim was granted, and epochs only rise.
//
// RenewHeld's assumption, by name: every claim a store grants is logged,
// and a call that returned an error changed nothing. Both hold because the
// concurrent mode arms no faults (ClaimDue logs each claim it returns, a
// won ClaimAgent is logged, the drain claims only after the workers
// stopped, and memory applies a call whole under its lock, SQLite and
// Postgres in one transaction). If faults are ever armed here (a reply
// lost after the store applied the call), RenewHeld must be revisited: an
// errored claim would then count as one that may have applied.
func (w *world) heldChecks() []string {
	var out []string
	idx := indexCalls(w.log.calls)
	for _, r := range w.log.calls {
		if r.Kind != "renew" || !r.OK {
			continue
		}
		for _, x := range r.Renewed {
			if d, ok := idx.dispossessed(r.Node, x, r); ok {
				out = append(out, fmt.Sprintf("RenewHeld: %s's renewal (calls %d-%d) renewed %s, but %s returned before it began and no claim of %s by %s at a higher epoch began before it returned",
					r.Node, r.Begin, r.End, x, describe(d), x, r.Node))
			}
			if c, ok := idx.closedBefore(x, r); ok {
				if c.Kind == "kill" {
					out = append(out, fmt.Sprintf("RenewHeld: %s's renewal (calls %d-%d) renewed %s, but %s's kill of %s (calls %d-%d) closed it before the renewal began",
						r.Node, r.Begin, r.End, x, c.By, c.Agent, c.Begin, c.End))
				} else {
					out = append(out, fmt.Sprintf("RenewHeld: %s's renewal (calls %d-%d) renewed %s, but %s's commit (calls %d-%d) closed it before the renewal began",
						r.Node, r.Begin, r.End, x, c.Node, c.Begin, c.End))
				}
			}
		}
	}
	for _, x := range w.log.calls {
		if !x.OK || (x.Kind != "release" && x.Kind != "commit") {
			continue
		}
		d, ok := idx.fencedBy(x)
		switch {
		case !ok:
		case x.Kind == "release":
			out = append(out, fmt.Sprintf("ReleaseHeld: %s's release of %s at epoch %d (calls %d-%d) was accepted, but %s returned before it began", x.Node, x.Agent, x.Epoch, x.Begin, x.End, describe(d)))
		default:
			out = append(out, fmt.Sprintf("FencedCommit: %s's commit of %s at epoch %d step %d (calls %d-%d) landed, but %s returned before it began", x.Node, x.Agent, x.Epoch, x.Step, x.Begin, x.End, describe(d)))
		}
	}
	return out
}

// fencedBy is an OK claim of x's agent at an epoch higher than x's that
// returned before x began: x's epoch was fenced when the store applied it
// (ReleaseHeld, FencedCommit).
func (idx callIndex) fencedBy(x call) (call, bool) {
	for _, c := range idx[x.Agent] {
		if c.Kind == "claim" && c.OK && c.Epoch > x.Epoch && c.End < x.Begin {
			return c, true
		}
	}
	return call{}, false
}

// describe names a call of the log in a message.
func describe(c call) string {
	return fmt.Sprintf("the %s of %s at epoch %d by %s (calls %d-%d)", c.Kind, c.Agent, c.Epoch, c.Node, c.Begin, c.End)
}

// callIndex is the log's calls by agent.
type callIndex map[string][]call

func indexCalls(calls []call) callIndex {
	idx := callIndex{}
	for _, c := range calls {
		if c.Agent != "" {
			idx[c.Agent] = append(idx[c.Agent], c)
		}
		// a kill is also a call about every actor of its subtree
		for _, id := range c.Closes {
			if id != c.Agent {
				idx[id] = append(idx[id], c)
			}
		}
	}
	return idx
}

// dispossessed is the call that proves node did not hold agent when the
// store applied r (heldChecks, RenewHeld): an OK claim of agent by another
// node, or an OK release of it, that returned before r began, with no OK
// claim of agent by node at a higher epoch than its own begun before r
// returned.
func (idx callIndex) dispossessed(node, agent string, r call) (call, bool) {
	for _, d := range idx[agent] {
		if !d.OK || d.End >= r.Begin || !(d.Kind == "claim" && d.Node != node || d.Kind == "release") {
			continue
		}
		back := false
		for _, c := range idx[agent] {
			if c.Kind == "claim" && c.OK && c.Node == node && c.Epoch > d.Epoch && c.Begin < r.End {
				back = true
				break
			}
		}
		if !back {
			return d, true
		}
	}
	return call{}, false
}

// closedBefore is an OK commit that closed agent, or an OK kill of a
// subtree that held it, that returned before r began.
func (idx callIndex) closedBefore(agent string, r call) (call, bool) {
	for _, c := range idx[agent] {
		closes := c.Kind == "commit" && c.Closed || c.Kind == "kill" && slices.Contains(c.Closes, agent)
		if closes && c.OK && c.End < r.Begin {
			return c, true
		}
	}
	return call{}, false
}

// provenExpiry is the earliest lease the store can have held when it
// applied b, of the setters (a's claim first, then the renewals that may
// have been applied between a and b): the last setter the store applied is
// one no other setter surely followed, where a renewal surely came between
// a and b when it began after a returned and returned before b began, and
// a setter surely came before a renewal that began after it returned. The
// earliest expiry among those candidates is proven; by is its call.
func provenExpiry(setters []call, a, b call) (expiry time.Time, by call, ok bool) {
	surely := func(c call) bool { return c.Kind == "renew" && c.Begin > a.End && c.End < b.Begin }
	for _, c := range setters {
		followed := false
		for _, d := range setters {
			if surely(d) && d.Begin > c.End {
				followed = true
				break
			}
		}
		if followed {
			continue
		}
		if t := c.At.Add(TTL); !ok || t.Before(expiry) {
			expiry, by, ok = t, c, true
		}
	}
	return expiry, by, ok
}

// history is what the log and the ledger say of one agent: for reading a
// failure.
func (w *world) history(snap *Snapshot, agent string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "history of %s:\n", agent)
	for _, c := range w.log.calls {
		if c.Agent == agent {
			fmt.Fprintf(&b, "  call %d-%d %s %s e%d s%d ok=%v %s\n", c.Begin, c.End, c.Kind, c.Node, c.Epoch, c.Step, c.OK, c.Code)
		}
	}
	for _, v := range views(snap) {
		for _, e := range v.Ledger {
			if e.FromAgent == agent || e.ToAgent == agent || (e.Step != nil && e.Step.AgentID == agent) {
				ep := e.Epoch
				if e.Step != nil {
					fmt.Fprintf(&b, "  %d step e%d s%d processed=%v final=%v\n", e.Pos, e.Step.Epoch, e.Step.Step, e.Step.Processed, e.Step.Final)
					continue
				}
				fmt.Fprintf(&b, "  %d %s %s %s→%s seq=%d e%d %s\n", e.Pos, e.Entry, e.Kind, e.FromAgent, e.ToAgent, e.Seq, ep, e.Payload)
			}
		}
	}
	return b.String()
}

// ackOwed is the module host's delivery at teardown: every owed lifecycle
// call made and acknowledged.
func ackOwed(ctx context.Context, s Store) string {
	owed, err := s.OwedLifecycleCalls(ctx, "", 0)
	if err != nil {
		return "teardown owed: " + err.Error()
	}
	for _, c := range owed {
		if err := s.AckLifecycleCall(ctx, c.Session, c.ID); err != nil {
			return "teardown ack: " + err.Error()
		}
	}
	return ""
}

// moduleHost is the module host's delivery under the race (A's OpOwed): it
// lists the owed lifecycle calls (of one session or of every one) and
// acknowledges a few, while the archiver ends sessions and the nodes close
// and fork them. An acknowledgment is recorded by what it was for: a key
// owed again later (a purge after an archive) is then both, which the
// invariant accepts.
func (w *world) moduleHost(ctx context.Context, r *rand.Rand, ops int) {
	for i := 0; i < ops/4; i++ {
		op := Op{Kind: OpOwed, Limit: pickOf(r, 0, 1, 3), Max: r.Intn(3), Again: r.Intn(3) == 0}
		if r.Intn(2) == 0 {
			all := w.sessions()
			op.Session = all[r.Intn(len(all))]
		}
		res := Exec(ctx, w.s, op)
		w.ackMu.Lock()
		for k := range res.Acked {
			w.acked[lifecycleKey(res.Owed[k])] = true
		}
		w.ackMu.Unlock()
		for _, c := range []string{res.Code, res.MarkCode} {
			if c != "" && !strings.HasPrefix(c, "conflict.store_retry") && !strings.HasPrefix(c, "unavailable") {
				w.fail("module host's %s: %s", op, c)
			}
		}
	}
}
