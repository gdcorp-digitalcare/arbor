package stress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
)

var nilCtx = context.Background()

// Harness is one fresh, empty store for one run.
type Harness struct {
	Store Store
	// Rows counts the rows of every kernel table (nil: the store cannot be
	// asked): after a run's teardown deletes every session, each must be 0.
	Rows func(ctx context.Context) (map[string]int, error)
	// Close releases it (nil: nothing to release).
	Close func()
}

// Factory makes a fresh harness.
type Factory func(t testing.TB) Harness

// Budget is how much a run does.
type Budget struct {
	Seeds int   // how many seeds
	First int64 // the first seed
	Ops   int   // operations per seed before the drain
	// Shrink bounds the replays the shrinker may spend (0: no shrinking),
	// and ShrinkTime the time (0: two minutes).
	Shrink     int
	ShrinkTime time.Duration
	// Full, when > 1, observes the whole world every Full operations and,
	// between, only what the operation touched (a store whose reads are
	// slow).
	Full int
	// Cover makes the run a store's per-push coverage test (cover.go): at
	// this budget, unchanged by the environment, every named situation of
	// the mode must occur, or its "coverage" subtest fails naming it.
	Cover bool
	// Consistency adds the consistency checker's checks to the invariants
	// a sequential run checks (ConsistencyInvariant). Off by default and set
	// by no environment variable: the nightly does not run it until it is
	// switched on.
	Consistency bool
	// Process is what the run reads of the process and writes to it, its
	// caller's to give (the harness reads no environment and touches no
	// file of its own); the zero value reads nothing and writes nothing.
	Process Process
}

// Process is the process as a run sees it: its environment (Getenv, the
// ARBOR_STRESS_* variables) and the files of a failing trace (ReadFile,
// WriteFile, TempDir). A nil function reads nothing, writes nothing.
type Process struct {
	Getenv    func(string) string
	ReadFile  func(string) ([]byte, error)
	WriteFile func(string, []byte) error // creating the file's directory
	TempDir   func() string
}

func (p Process) getenv(k string) string {
	if p.Getenv == nil {
		return ""
	}
	return p.Getenv(k)
}

// Env overlays the environment on b: ARBOR_STRESS_SEEDS (how many),
// ARBOR_STRESS_FIRST (the first seed), ARBOR_STRESS_SEED (one seed only),
// ARBOR_STRESS_OPS, ARBOR_STRESS_SHRINK. ARBOR_STRESS_COVER, read by the
// coverage subtest, asserts coverage at any budget (coverageVerdict).
func (b Budget) Env() Budget {
	env := b.Process.getenv
	if n, err := strconv.Atoi(env("ARBOR_STRESS_SEEDS")); err == nil && n > 0 {
		b.Seeds = n
	}
	if n, err := strconv.ParseInt(env("ARBOR_STRESS_FIRST"), 10, 64); err == nil {
		b.First = n
	}
	if n, err := strconv.ParseInt(env("ARBOR_STRESS_SEED"), 10, 64); err == nil {
		b.First, b.Seeds = n, 1
	}
	if n, err := strconv.Atoi(env("ARBOR_STRESS_OPS")); err == nil && n > 0 {
		b.Ops = n
	}
	if n, err := strconv.Atoi(env("ARBOR_STRESS_SHRINK")); err == nil {
		b.Shrink = n
	}
	return b
}

// invariantsOnly says ARBOR_STRESS_INVARIANTS_ONLY is set: the sequential
// mode checks the invariants on every operation and leaves the model's
// comparison out.
func (b Budget) invariantsOnly() bool { return b.Process.getenv("ARBOR_STRESS_INVARIANTS_ONLY") != "" }

// Failure is a run that went wrong: what fired, where, and the trace that
// reproduces it.
type Failure struct {
	Seed  int64
	Store string
	Key   string // what fired: "result", "state", "invariant:<name>", "teardown", "error"
	At    int    // the operation it fired after (index in Trace)
	Msg   string
	Trace []Op
}

func (f *Failure) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "stress: %s failed on seed %d of generator %d after op %d of %d: %s\n%s\n", f.Store, f.Seed, GeneratorVersion, f.At, len(f.Trace), f.Key, f.Msg)
	b.WriteString("trace:\n")
	for i, op := range f.Trace {
		fmt.Fprintf(&b, "  %3d %s\n", i, op)
	}
	return b.String()
}

// Sequential runs the sequential, exact mode on stores made by f: per seed,
// every operation applied to the model and to the store, one at a time,
// and everything observable compared after each (and the invariants
// checked on the store's state), then a drain to quiescence and a teardown
// that deletes every session. A failure is shrunk, written out
// (ARBOR_STRESS_OUT) and reported with its seed and trace.
func Sequential(t *testing.T, store string, f Factory, b Budget) {
	t.Helper()
	given := b
	b = b.Env()
	if path := b.Process.getenv("ARBOR_STRESS_TRACE"); path != "" {
		trace, err := b.Process.ReadTrace(path)
		if err != nil {
			t.Fatal(err)
		}
		if fail := replay(t, store, f, trace, b, ""); fail != nil {
			t.Fatal(fail.Error())
		}
		return
	}
	start := time.Now()
	t.Logf("stress %s: generator %d, %d seeds from %d × %d ops", store, GeneratorVersion, b.Seeds, b.First, b.Ops)
	stats, cover := Stats{}, Coverage{}
	for i := 0; i < b.Seeds; i++ {
		seed := b.First + int64(i)
		mine := Coverage{}
		fail := runSeed(t, store, f, seed, b, stats, mine)
		cover.merge(mine)
		if fail == nil {
			continue
		}
		if b.Shrink > 0 {
			fail = Shrink(t, store, f, fail, b)
		}
		path := b.Process.WriteTrace(fail)
		t.Fatalf("%s\nreplay: ARBOR_STRESS_TRACE=%s (or ARBOR_STRESS_SEED=%d: seed %d of generator %d)\nthe situations of seed %d (cover.go), to its failure:\n%s", fail.Error(), path, fail.Seed, fail.Seed, GeneratorVersion, fail.Seed, mine.Table("sequential"))
	}
	t.Logf("stress %s: %d seeds × %d ops in %s\n%s\nsituations (cover.go):\n%s", store, b.Seeds, b.Ops, time.Since(start).Round(time.Millisecond), stats, cover.Table("sequential"))
	checkCoverage(t, "sequential", given, b, cover)
}

// Stats counts what the runs did: each operation kind (and illegal class)
// accepted or refused, by code.
type Stats map[string]int

func (s Stats) add(op Op, r Result, hasChildren func(string) bool) {
	k := string(op.Kind)
	if op.Illegal != "" {
		k += "[" + op.Illegal + "]"
	}
	if r.Code != "" {
		k += " ✗" + r.Code
	} else {
		k += " ✓"
	}
	s[k]++
	if op.Kind == OpCommit && r.Code == "" {
		for _, x := range op.Commit.Out.Send {
			switch {
			case x.Spawn != nil:
				s["  sent spawn"]++
			case x.Type == string(domain.KindTerminate):
				s["  sent terminate"]++
				if op.Illegal == "" && hasChildren != nil && hasChildren(string(x.To)) {
					s["  sent terminate to a child with children"]++
				}
			default:
				s["  sent "+string(x.To)[:min(len(x.To), 8)]]++
			}
		}
		if len(op.Commit.Out.Subscribe) > 0 {
			s["  subscribed"]++
		}
	}
}

func (s Stats) String() string {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "  %-60s %d\n", k, s[k])
	}
	return b.String()
}

// run is one execution: the model and a store side by side.
type run struct {
	t          testing.TB
	store      string
	h          Harness
	m          *Model
	sessions   []string
	gone       map[string]string
	full       int
	invariants bool // ARBOR_STRESS_INVARIANTS_ONLY (Budget.invariantsOnly)
	consist    bool // Budget.Consistency
	n          int
	// acked is the owed calls the run acknowledged since their session's
	// latest end (session|module|call), purged the modules each purged
	// session's app used, and seen the newest owed id the model has given
	// (LifecycleCallsOwedOrAcked's facts)
	acked  map[string]bool
	purged map[string][]string
	seen   int64
	views  map[string]*SessionView // the store's raw state of each session as last observed
}

func newRun(t testing.TB, store string, f Factory, b Budget) *run {
	return &run{t: t, store: store, h: f(t), m: NewModel(), gone: map[string]string{}, full: b.Full, invariants: b.invariantsOnly(), consist: b.Consistency, views: map[string]*SessionView{},
		acked: map[string]bool{}, purged: map[string][]string{}}
}

func (r *run) close() {
	if r.h.Close != nil {
		r.h.Close()
	}
}

// step applies op to both and checks everything; it returns the model's
// result, or a failure.
func (r *run) step(op Op) (Result, *Failure) {
	ctx := context.Background()
	fail := func(key, msg string) (Result, *Failure) {
		return Result{}, &Failure{Store: r.store, Key: key, At: r.n, Msg: msg}
	}
	if op.Kind == OpDelete {
		if s := r.m.sessions[op.Session]; s != nil && s.Status == domain.SessionClosed {
			for _, a := range r.m.agents {
				if a.SessionID == op.Session {
					r.gone[a.ID] = op.Session
				}
			}
		}
	}
	var archiving []string // the agents an archive removes, when it stands
	if op.Kind == OpArchive {
		for _, a := range r.m.agents {
			if a.SessionID == op.Session {
				archiving = append(archiving, a.ID)
			}
		}
	}
	touched, full := r.touched(op)
	got := Exec(ctx, r.h.Store, op)
	var purging []string // the modules a purge's session's app used
	if s := r.m.sessions[op.Session]; op.Kind == OpDelete && s != nil {
		purging = usesOf(*s)
	}
	want := Exec(ctx, r.m, op)
	r.noteLifecycle(op, want, purging)
	if op.Kind == OpArchive && want.Code == "" {
		for _, id := range archiving {
			r.gone[id] = op.Session
		}
	}
	for _, id := range []string{sessionMade(op, want)} {
		if id != "" && !slices.Contains(r.sessions, id) {
			r.sessions = append(r.sessions, id)
		}
	}
	defer func() { r.n++ }()

	if sid := sessionMade(op, want); sid != "" {
		touched = append(touched, sid)
	}
	only := map[string]bool{op.Agent: true}
	if op.Commit != nil {
		only[op.Commit.AgentID] = true
	}
	observe := func(st Store) (*Snapshot, error) {
		if full {
			return Observe(ctx, st, r.sessions, r.gone, op.At)
		}
		return ObserveAgents(ctx, st, touched, only, op.At)
	}
	after, err := observe(r.h.Store)
	if err != nil {
		return fail("error", "observe: "+err.Error())
	}
	model, err := observe(r.m)
	if err != nil {
		return fail("error", "observe the model: "+err.Error())
	}
	nm, ns := Normalize(model), Normalize(after)
	wr, gr := NormalizeResult(want, PositionsOf(model)), NormalizeResult(got, PositionsOf(after))
	if r.invariants {
		// the model's comparison off: what the named invariants catch alone
		// (the mutation runs report it), on every operation
		if v := Check(ns, r.facts(model)); len(v) > 0 {
			return fail("invariant:"+v[0].Invariant, v[0].Detail)
		}
		wr, nm = gr, ns
	}
	// The order of the checks: the run compares the store with the model
	// (the result, then the state) before it checks the invariants, so a
	// store's own defect is reported as result or state. The invariants are
	// the second net, for a defect the model shares with the store; a state
	// failure is not an invariant having missed. Invariants-only mode
	// (ARBOR_STRESS_INVARIANTS_ONLY=1, above) is how an invariant is shown to
	// see a store's defect on its own.
	if !reflect.DeepEqual(wr, gr) {
		if d := Diff(JSON(wr), JSON(gr), 80); d != "" {
			return fail("result", fmt.Sprintf("%s returned differently from the model\n%s", op.Kind, d))
		}
	}
	if !reflect.DeepEqual(nm, ns) {
		if d := Diff(JSON(nm), JSON(ns), 120); d != "" {
			return fail("state", fmt.Sprintf("after %s the store's state differs from the model's\n%s", op.Kind, d))
		}
	}
	if full {
		if v := Check(ns, r.facts(model)); len(v) > 0 {
			return fail("invariant:"+v[0].Invariant, v[0].Detail)
		}
	}
	before := &Snapshot{Sessions: map[string]*SessionView{}}
	for id := range after.Sessions {
		if v, ok := r.views[id]; ok {
			before.Sessions[id] = v
		}
	}
	if v := r.transitionChecks(op, got, before, after); len(v) > 0 {
		return fail("invariant:"+v[0].Invariant, v[0].Detail)
	}
	for id, v := range after.Sessions {
		r.views[id] = v
	}
	return want, nil
}

// touched is the sessions op can change, and whether to observe the whole
// world instead (every Full-th operation, and the operations that reach
// across sessions).
func (r *run) touched(op Op) ([]string, bool) {
	every := r.full
	if every <= 0 {
		every = 10
	}
	switch op.Kind {
	case OpClaimDue, OpRenew, OpSweep, OpDelete, OpArchive, OpCrash, OpOwed:
		return nil, true
	}
	if r.invariants {
		return nil, true
	}
	if r.n%every == 0 {
		return nil, true
	}
	var out []string
	add := func(id string) {
		if id != "" && !slices.Contains(out, id) && slices.Contains(r.sessions, id) {
			out = append(out, id)
		}
	}
	add(op.Session)
	if a := r.m.agents[op.Agent]; a != nil {
		add(a.SessionID)
	}
	if op.Commit != nil {
		if a := r.m.agents[op.Commit.AgentID]; a != nil {
			add(a.SessionID)
		}
	}
	if op.Message != nil {
		add(op.Message.SessionID)
		if a := r.m.agents[op.Message.ToAgent]; a != nil {
			add(a.SessionID)
		}
	}
	if op.Fork != nil {
		add(op.Fork.From)
	}
	if len(out) == 0 && op.Kind != OpCreate {
		return nil, true
	}
	return out, false
}

// facts are what the invariants need beyond a snapshot, from the model:
// where each binding started, when each closed agent closed.
func (r *run) facts(model *Snapshot) Facts {
	p := PositionsOf(model)
	f := Facts{Starts: map[string]int64{}, Gone: r.gone, Acked: r.acked, Purged: r.purged, MadeClosing: r.m.madeClosing, Consistency: r.consist}
	for id, b := range r.m.binds {
		f.Starts[id] = p.Of(b.Start)
	}
	return f
}

// noteLifecycle keeps the run's record of the owed calls: an end newly owed
// (a row the model gave since the last operation) forgets the
// acknowledgments of its session's calls it owes again (all of them, for a
// deleted call, which supersedes the rest); an acknowledgment is recorded;
// a purge records the modules its session's app used.
func (r *run) noteLifecycle(op Op, want Result, purging []string) {
	for _, c := range r.m.owed {
		if c.ID <= r.seen {
			continue
		}
		r.seen = c.ID
		for k := range r.acked {
			if strings.HasPrefix(k, c.Session+"|") && (c.Call == domain.ModuleSessionDeleted || k == lifecycleKey(c)) {
				delete(r.acked, k)
			}
		}
	}
	if op.Kind == OpOwed && want.Code == "" {
		for i := range want.Acked {
			r.acked[lifecycleKey(want.Owed[i])] = true
		}
	}
	if op.Kind == OpDelete && want.Deleted && len(purging) > 0 {
		r.purged[op.Session] = purging
	}
}

// lifecycleKey names an owed call by what it is: session|module|call.
func lifecycleKey(c domain.LifecycleCall) string { return c.Session + "|" + c.Module + "|" + c.Call }

func sessionMade(op Op, r Result) string {
	switch {
	case op.Kind == OpCreate && r.Code == "":
		return op.Create.Session.ID
	case op.Kind == OpFork && r.Code == "":
		return op.Fork.NewID
	case op.Kind == OpArchive && op.Import != "" && r.Code == "" && r.ImportCode == "":
		return op.Import
	}
	return ""
}

// transitionChecks are the invariants about one operation, on the store's
// raw state before and after it.
func (r *run) transitionChecks(op Op, got Result, before, after *Snapshot) []Violation {
	var out []Violation
	add := func(name, format string, args ...any) {
		out = append(out, Violation{Invariant: name, Detail: fmt.Sprintf(format, args...)})
	}
	// what one operation may change in the sessions observed, before and after
	before, after = timeless(before), timeless(after)
	before.Find, before.Partitions, before.Gone, before.Owed = nil, nil, nil, nil
	after.Find, after.Partitions, after.Gone, after.Owed = nil, nil, nil, nil
	// each agent's own reads where both observed them
	for id, a := range after.Sessions {
		b := before.Sessions[id]
		if a == nil || b == nil {
			continue
		}
		a.Own, b.Own = common(a.Own, b.Own)
		a.Back, b.Back = common(a.Back, b.Back)
		a.Turn, b.Turn = common(a.Turn, b.Turn)
	}
	// a late archive's fact is the operation's own write, made before the
	// archive it makes stale: the archive's refusal changes nothing past it
	if got.Refused() && !(op.Kind == OpArchive && op.Late && got.Code == domain.CodeArchiveStale) {
		if !reflect.DeepEqual(before, after) {
			if d := Diff(JSON(before), JSON(after), 60); d != "" {
				add("RefusedChangesNothing", "%s was refused (%s) but the state changed\n%s", op.Kind, got.Code, d)
			}
		}
		return out
	}
	agentBefore := func(id string) *domain.Agent {
		for _, v := range before.Sessions {
			if v == nil {
				continue
			}
			for i := range v.Agents {
				if v.Agents[i].ID == id {
					return &v.Agents[i]
				}
			}
		}
		return nil
	}
	switch op.Kind {
	case OpClaim, OpClaimDue:
		for _, c := range got.Claims {
			prev := agentBefore(c.Agent.ID)
			if prev != nil && prev.LeaseHolder != "" && prev.LeaseHolder != op.Node && prev.LeaseExpiresAt != nil && prev.LeaseExpiresAt.After(op.At) {
				add("LeaseExclusive", "%s claimed %s at %s while %s held it until %s", op.Node, c.Agent.ID, op.At.Format(time.TimeOnly), prev.LeaseHolder, prev.LeaseExpiresAt.Format(time.TimeOnly))
			}
			if prev != nil && c.Agent.Epoch != prev.Epoch+1 {
				add("LeaseExclusive", "a claim of %s moved the epoch from %d to %d", c.Agent.ID, prev.Epoch, c.Agent.Epoch)
			}
		}
	case OpCommit:
		if prev := agentBefore(op.Agent); prev != nil && prev.Epoch != op.Commit.Epoch {
			add("FencedCommit", "a commit at epoch %d landed on %s at epoch %d", op.Commit.Epoch, op.Agent, prev.Epoch)
		}
	case OpDelete, OpArchive:
		for id, v := range before.Sessions {
			if id == op.Session {
				continue
			}
			if d := Diff(JSON(v), JSON(after.Sessions[id]), 40); d != "" {
				add("DeleteTouchesNoOtherSession", "deleting %s changed %s\n%s", op.Session, id, d)
			}
		}
	case OpFork:
		out = append(out, forkChecks(op, before, after)...)
	}
	return out
}

// common is a and b each kept to the keys both have.
func common[V any](a, b map[string]V) (map[string]V, map[string]V) {
	x, y := map[string]V{}, map[string]V{}
	for k, v := range a {
		if w, ok := b[k]; ok {
			x[k], y[k] = v, w
		}
	}
	return x, y
}

// timeless is s without what depends on the time it was read at (what is
// due): two reads at different times of an unchanged store are equal.
func timeless(s *Snapshot) *Snapshot {
	c := *s
	c.Sessions = map[string]*SessionView{}
	if s.Sessions == nil {
		c.Sessions = nil
	}
	for id, v := range s.Sessions {
		if v == nil {
			c.Sessions[id] = nil
			continue
		}
		x := *v
		x.Due = nil
		c.Sessions[id] = &x
	}
	return &c
}

// RunSeed is one seed: generate and apply, drain, tear down.
func RunSeed(t testing.TB, store string, f Factory, seed int64, b Budget) *Failure {
	return runSeed(t, store, f, seed, b, Stats{}, nil)
}

// runSeed is one seed, its operations counted in stats and its situations
// in cover (nil: none).
func runSeed(t testing.TB, store string, f Factory, seed int64, b Budget, stats Stats, cover Coverage) *Failure {
	r := newRun(t, store, f, b)
	defer r.close()
	defer func() { cover.merge(r.m.cover) }() // the model's counts (cover.go), to the failure if one
	g := NewGen(seed, r.m)
	g.Skip = skipped()
	var trace []Op
	finish := func(fail *Failure) *Failure {
		if fail != nil {
			fail.Seed, fail.Trace = seed, trace
		}
		return fail
	}
	apply := func(op Op) *Failure {
		trace = append(trace, op)
		res, fail := r.step(op)
		if fail != nil {
			return fail
		}
		stats.add(op, res, func(id string) bool {
			for _, a := range r.m.agents {
				if a.ParentID == id {
					return true
				}
			}
			return false
		})
		g.Observe(op, res)
		return nil
	}
	for i := 0; i < b.Ops; i++ {
		if fail := apply(g.Next()); fail != nil {
			return finish(fail)
		}
	}
	for op, ok := g.Drain(); ok; op, ok = g.Drain() {
		if fail := apply(op); fail != nil {
			return finish(fail)
		}
	}
	return finish(r.end(g.now, true))
}

// end is what follows a trace: the liveness check at quiescence (when
// asked), then the teardown (every live session's roots killed, every
// session deleted, each checked like any operation) and the check that no
// row is left.
func (r *run) end(now time.Time, quiet bool) *Failure {
	if quiet {
		if fail := r.quiet(now); fail != nil {
			return fail
		}
	}
	g := NewGen(0, r.m)
	g.now = now
	for _, id := range r.sessions {
		g.Seen(id)
	}
	for _, op := range g.Teardown() {
		if _, fail := r.step(op); fail != nil {
			fail.Key = "teardown:" + fail.Key
			return fail
		}
	}
	return r.empty()
}

// quiet is the liveness check at quiescence.
func (r *run) quiet(now time.Time) *Failure {
	snap, err := Observe(context.Background(), r.h.Store, r.sessions, r.gone, now)
	if err != nil {
		return &Failure{Store: r.store, Key: "error", At: r.n, Msg: err.Error()}
	}
	if v := Quiescent(snap, now); len(v) > 0 {
		return &Failure{Store: r.store, Key: "invariant:" + v[0].Invariant, At: r.n, Msg: v[0].Detail}
	}
	return nil
}

// empty is the teardown's check: every session deleted, no row left.
func (r *run) empty() *Failure {
	if r.h.Rows == nil {
		return nil
	}
	rows, err := r.h.Rows(context.Background())
	if err != nil {
		return &Failure{Store: r.store, Key: "error", At: r.n, Msg: err.Error()}
	}
	var left []string
	for table, n := range rows {
		if n > 0 {
			left = append(left, fmt.Sprintf("%s=%d", table, n))
		}
	}
	slices.Sort(left)
	if len(left) > 0 {
		return &Failure{Store: r.store, Key: "invariant:DeleteLeavesNoRow", At: r.n, Msg: "after every session was deleted, rows remain: " + strings.Join(left, ", ")}
	}
	return nil
}

// Replay runs a fixed trace on a fresh store and model, checking as a seed
// run does, then the rest of a run: the drain, then the end (end): the
// liveness check unless want names another failure (a shrink chasing it),
// the teardown, no row left.
func Replay(t testing.TB, store string, f Factory, trace []Op, full int) *Failure {
	return replay(t, store, f, trace, Budget{Full: full}, "")
}

func replay(t testing.TB, store string, f Factory, trace []Op, b Budget, want string) *Failure {
	r := newRun(t, store, f, b)
	defer r.close()
	now := t0
	trace = slices.Clone(trace)
	for i, op := range trace {
		if _, fail := r.step(op); fail != nil {
			fail.Trace = trace[:i+1]
			return fail
		}
		now = op.At
	}
	// a trace cut short (a failure's, which stops where it failed, or a
	// shrinker's candidate) is drained as a seed's run is before its
	// liveness is checked, and the drain's operations join the trace, so the
	// trace a failure reports replays alone; a trace that ran its drain
	// already drains nothing more, and ends at its last operation's time
	g := NewGen(0, r.m)
	g.now = now
	for op, ok := g.Drain(); ok; op, ok = g.Drain() {
		trace = append(trace, op)
		res, fail := r.step(op)
		if fail != nil {
			fail.Trace = trace
			return fail
		}
		g.Observe(op, res)
		now = g.now
	}
	fail := r.end(now, want == "" || want == "invariant:Liveness")
	if fail != nil {
		fail.Trace = trace
	}
	return fail
}

// Shrink drops operations from fail's trace while the same check still
// fails (delta debugging: halves, then quarters, ... then single
// operations), within the budget's replays.
func Shrink(t testing.TB, store string, f Factory, fail *Failure, b Budget) *Failure {
	best := fail
	replays := 0
	deadline := time.Now().Add(b.ShrinkTime)
	if b.ShrinkTime <= 0 {
		deadline = time.Now().Add(2 * time.Minute)
	}
	try := func(trace []Op) *Failure {
		if replays >= b.Shrink || time.Now().After(deadline) {
			return nil
		}
		replays++
		got := replay(t, store, f, trace, b, best.Key)
		if got != nil && got.Key == best.Key {
			got.Seed = fail.Seed
			return got
		}
		return nil
	}
	for chunk := len(best.Trace) / 2; chunk >= 1; {
		removed := false
		for i := 0; i+chunk <= len(best.Trace); {
			cand := append(slices.Clone(best.Trace[:i]), best.Trace[i+chunk:]...)
			if got := try(cand); got != nil {
				best, removed = got, true
				continue
			}
			i += chunk
		}
		if replays >= b.Shrink || time.Now().After(deadline) {
			break
		}
		if !removed {
			chunk /= 2
		}
	}
	return best
}

// WriteTrace writes the failing trace as JSON lines to ARBOR_STRESS_OUT
// (default: the temp dir) and returns its path.
func (p Process) WriteTrace(f *Failure) string {
	if p.WriteFile == nil {
		return "(not written: no files)"
	}
	dir := p.getenv("ARBOR_STRESS_OUT")
	if dir == "" && p.TempDir != nil {
		dir = p.TempDir()
	}
	path := filepath.Join(dir, fmt.Sprintf("stress-%s-seed%d.jsonl", strings.ReplaceAll(f.Store, "/", "_"), f.Seed))
	var w bytes.Buffer
	for _, op := range f.Trace {
		b, _ := json.Marshal(op)
		w.Write(b)
		w.WriteByte('\n')
	}
	if err := p.WriteFile(path, w.Bytes()); err != nil {
		return "(not written: " + err.Error() + ")"
	}
	_ = p.WriteFile(path+".txt", []byte(f.Error()))
	return path
}

// ReadTrace reads a trace WriteTrace wrote.
func (p Process) ReadTrace(path string) ([]Op, error) {
	if p.ReadFile == nil {
		return nil, fmt.Errorf("stress: no files to read %s from", path)
	}
	b, err := p.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseTrace(b)
}

// ParseTrace is a trace from the JSON lines WriteTrace writes.
func ParseTrace(b []byte) ([]Op, error) {
	var out []Op
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var op Op
		if err := json.Unmarshal([]byte(line), &op); err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}
