package coordtest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The prev of a stream's row, held to its definition on generated
// sessions (docs/read-write.md §4.6, the pump's page; ST-5). A stream's
// rows are the outbox rows with an audience (not For none) that a stream
// binding of their session carries, each on the stream binding with the
// lowest id that matches it (domain.MatchBinding); a row's prev is the
// position of the row before it on the same binding, delivered or not,
// whoever it is addressed to, 0 for the first. The definition is written
// here once, in Go, over the session's own rows (the ledger, the actors,
// the bindings), and every read a stream's readers make is held to it on
// every store: whatever way a store finds a prev (a search, a column
// written with the row, a pass over every row), it serves this one.
//
// The sessions are generated from seeds (a failure names its seed, the
// session, the read, the row, and both prevs), with the shapes a prev can
// get wrong: a root's own stream, an exposed child and a subtree on its
// root's stream, a binding made with history after rows exist (it moves
// old rows to its stream), a forest binding with the lowest id of all,
// rows for no one between rows with an audience, a typed binding below the
// rest, a supervisor writing on another root's stream, withdrawn timers, a
// closed child that bounces what is sent to it, the close's outcome row,
// a fork (a prefix, and both sides going on after it) and an import (an
// archive of the closed session, and a prefix of it), reads paged at
// every offset.

// genRand is a small deterministic generator (the suite draws nothing from
// the wall clock or a global source).
type genRand struct{ s uint64 }

func (r *genRand) n(k int) int {
	r.s = r.s*6364136223846793005 + 1442695040888963407
	return int((r.s >> 33) % uint64(k))
}

// genWorld is one seed's sessions on a store.
type genWorld struct {
	t    *testing.T
	s    BindingsStore
	r    *genRand
	seed int
	// every session the case made on the store (the seeds' all), for the read that names none
	all *[]string
	// what the generator marked delivered, by session; a fork's and an
	// import's rows are as the store made them (read, never assumed)
	delivered map[string]map[int64]bool
	clock     int
	full      bool
	checks    int
	rows      map[string]int // rows of the definition by binding, over every check
	reads     int
}

func (w *genWorld) add(session string) { *w.all = append(*w.all, session) }

func (w *genWorld) now() time.Time {
	w.clock++
	return T0().Add(time.Duration(w.clock) * time.Second)
}

func genAgent(session, aid, parent string, exposed bool) domain.Agent {
	a := domain.Agent{ID: aid, SessionID: session, ParentID: parent, DefinitionURN: "care:gen:1", Status: domain.AgentInitializing,
		State: raw(`{}`), MaxLifetimeAt: T0().Add(24 * time.Hour), CreatedAt: T0()}
	if exposed {
		a.Modules = map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)}
	}
	return a
}

// commit is one step of agent a (it consumes what is due) sending sends;
// false when the agent cannot be claimed (it closed, or is held).
func (w *genWorld) commit(a string, withdraw []string, sends ...domain.Send) bool {
	w.t.Helper()
	ctx := context.Background()
	now := w.now()
	c, ok, err := w.s.ClaimAgent(ctx, a, nodeA, ttl, now)
	require.NoError(w.t, err, "seed %d: claim %s", w.seed, a)
	if !ok {
		return false
	}
	st := domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Withdraw: withdraw, Send: sends, Done: true}
	if c.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	require.NoError(w.t, w.s.CommitStep(ctx, domain.StepCommit{AgentID: a, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: st}, now), "seed %d: commit by %s", w.seed, a)
	require.NoError(w.t, w.s.ReleaseLease(ctx, a, c.Agent.Epoch), "seed %d: release %s", w.seed, a)
	return true
}

func genOut(kind string, n int, f domain.EntryFor) domain.Send {
	return domain.Send{To: domain.ToOutside, Type: kind, Body: raw(fmt.Sprintf(`{"n":%d}`, n)), For: f}
}

// a turn's sends: replies, whispers to a participant, a row for no one, a
// line, a heard entry, a fact, in a mix the generator draws
func (w *genWorld) sends(n int) []domain.Send {
	var out []domain.Send
	for range 1 + w.r.n(2) {
		switch w.r.n(8) {
		case 0, 1, 2:
			out = append(out, genOut("reply", n, domain.ForAll))
		case 3:
			out = append(out, genOut("whisper", n, domain.ForParticipant("p1")))
		case 4:
			out = append(out, genOut("note", n, domain.ForNone))
		case 5:
			out = append(out, genOut("line", n, domain.ForAll))
		case 6:
			out = append(out, domain.Send{To: domain.ToOutside, Type: domain.TypeHeard, Body: raw(fmt.Sprintf(`{"type":"ping","n":%d}`, n))})
		default:
			out = append(out, domain.Send{To: domain.ToNoOne, Type: "fact", Body: raw(fmt.Sprintf(`{"n":%d}`, n))})
		}
	}
	return out
}

// mark delivers some of the session's backlog, as the pump does.
func (w *genWorld) mark(session string, k int) {
	w.t.Helper()
	ctx := context.Background()
	es, err := w.s.StreamBacklog(ctx, domain.StreamQuery{Session: session, Limit: k})
	require.NoError(w.t, err, "seed %d", w.seed)
	if w.delivered[session] == nil {
		w.delivered[session] = map[int64]bool{}
	}
	for _, e := range es {
		if w.r.n(3) == 0 {
			continue
		}
		require.NoError(w.t, w.s.MarkDelivered(ctx, e.Binding, e.Pos, w.now()), "seed %d", w.seed)
		w.delivered[session][e.Pos] = true
	}
}

// refRow is a row of a stream as the definition has it.
type refRow struct {
	Pos     int64
	Binding string
	Stream  string
	Kind    string
	For     domain.EntryFor
	At      time.Time
	Prev    int64
}

// reference is the definition of the session's streams' rows and prevs,
// from the session's rows alone: the ledger's outbox rows, the actors, the
// stream bindings.
func (w *genWorld) reference(session string) []refRow {
	w.t.Helper()
	ctx := context.Background()
	agents, err := w.s.ListAgents(ctx, session)
	require.NoError(w.t, err)
	byID := map[string]*domain.Agent{}
	for i := range agents {
		byID[agents[i].ID] = &agents[i]
	}
	rootOf := func(a *domain.Agent) *domain.Agent {
		segs := strings.Split(strings.Trim(a.Path, "/"), "/")
		if len(segs) == 0 || segs[0] == "" {
			return a
		}
		if r := byID[segs[0]]; r != nil {
			return r
		}
		return a
	}
	bs, err := w.s.ListBindings(ctx, session)
	require.NoError(w.t, err)
	var streams []domain.Binding
	for _, b := range bs {
		if b.IsStream() {
			streams = append(streams, b)
		}
	}
	sort.Slice(streams, func(i, j int) bool { return streams[i].ID < streams[j].ID })
	rows, err := w.s.LedgerSince(ctx, session, 0, 0)
	require.NoError(w.t, err)
	last := map[string]int64{}
	var out []refRow
	for _, e := range rows {
		if e.Entry != "outbox" || e.For == domain.ForNone {
			continue
		}
		src := byID[e.FromAgent]
		if src == nil {
			continue
		}
		be := domain.BoundEntry{Pos: e.Pos, Source: src.ID, Entry: domain.BoundOutbox, Type: e.Kind, Body: e.Payload}
		for _, b := range streams {
			if _, ok := domain.MatchBinding(b, be, src, rootOf(src)); ok {
				out = append(out, refRow{Pos: e.Pos, Binding: b.ID, Stream: b.Target.Stream, Kind: e.Kind, For: e.For, At: e.At, Prev: last[b.ID]})
				last[b.ID] = e.Pos
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out
}

// undelivered is the session's positions not yet delivered: what the
// generator marked for a session it wrote alone, what the store reports
// for a fork's and an import's (which it made delivered or not itself).
func (w *genWorld) undelivered(session string, ref []refRow, tracked bool) map[int64]bool {
	w.t.Helper()
	out := map[int64]bool{}
	if tracked {
		for _, r := range ref {
			if !w.delivered[session][r.Pos] {
				out[r.Pos] = true
			}
		}
		return out
	}
	es, err := w.s.StreamBacklog(context.Background(), domain.StreamQuery{Session: session})
	require.NoError(w.t, err)
	for _, e := range es {
		out[e.Pos] = true
	}
	return out
}

func (r refRow) String() string {
	return fmt.Sprintf("{pos %d %s on %s for %v prev %d}", r.Pos, r.Kind, r.Binding, r.For, r.Prev)
}

func entryRow(e domain.StreamEntry) string {
	return fmt.Sprintf("{pos %d %s on %s for %v prev %d}", e.Pos, e.Kind, e.Binding, e.For, e.Prev)
}

// check holds every read of the session's streams to the definition: each
// stream and every stream, delivered rows or the backlog, from 0 and from
// positions inside the rows (and between them), under an age bound or
// none, in pages of 1, 3, 7 and whole. A page's rows are the definition's
// rows past the position in order, each with the definition's binding and
// prev.
func (w *genWorld) check(label, session string, tracked bool) {
	w.t.Helper()
	ctx := context.Background()
	w.checks++
	ref := w.reference(session)
	if w.rows == nil {
		w.rows = map[string]int{}
	}
	for _, r := range ref {
		w.rows[unplaced(r.Binding)]++
	}
	pending := w.undelivered(session, ref, tracked)
	streams := []string{""}
	seen := map[string]bool{}
	for _, r := range ref {
		if !seen[r.Stream] {
			seen[r.Stream] = true
			streams = append(streams, r.Stream)
		}
	}
	sort.Strings(streams[1:])
	for _, stream := range streams {
		for _, delivered := range []bool{true, false} {
			var rows []refRow
			for _, r := range ref {
				if (stream == "" || r.Stream == stream) && (delivered || pending[r.Pos]) {
					rows = append(rows, r)
				}
			}
			afters := []int64{0}
			if len(rows) > 0 {
				afters = append(afters, rows[len(rows)/2].Pos-1)
				if w.full {
					afters = append(afters, rows[len(rows)/3].Pos, rows[len(rows)*2/3].Pos, rows[len(rows)-1].Pos)
				}
			}
			olders := []time.Time{{}}
			if len(rows) > 1 && w.full {
				olders = append(olders, rows[len(rows)/2].At)
			}
			for _, after := range afters {
				for _, older := range olders {
					limits := []int{0, 3}
					if w.full {
						limits = []int{0, 1, 3, 7}
					}
					for _, limit := range limits {
						q := domain.StreamQuery{Session: session, Stream: stream, Delivered: delivered, After: after, OlderThan: older, Limit: limit}
						var want []refRow
						for _, r := range rows {
							if r.Pos > after && (older.IsZero() || r.At.Before(older)) {
								want = append(want, r)
							}
						}
						if limit > 0 && len(want) > limit {
							want = want[:limit]
						}
						got, err := w.s.StreamBacklog(ctx, q)
						require.NoError(w.t, err, "seed %d, %s, session %s: %+v", w.seed, label, session, q)
						w.reads++
						w.same(label, q, want, got)
					}
				}
			}
		}
	}
}

// same fails with the seed, the read, the row and both prevs when got is
// not want.
func (w *genWorld) same(label string, q domain.StreamQuery, want []refRow, got []domain.StreamEntry) {
	w.t.Helper()
	// the first row that differs (or where one ends), and the rows round it
	first := 0
	for first < len(want) && first < len(got) {
		g, r := got[first], want[first]
		if g.Pos != r.Pos || g.Binding != r.Binding || g.Stream != r.Stream || g.Kind != r.Kind || g.Prev != r.Prev {
			break
		}
		first++
	}
	if first == len(want) && first == len(got) {
		return
	}
	lo, hi := max(first-2, 0), first+3
	var wr, gr []string
	for i := lo; i < min(hi, len(want)); i++ {
		wr = append(wr, want[i].String())
	}
	for i := lo; i < min(hi, len(got)); i++ {
		gr = append(gr, entryRow(got[i]))
	}
	w.t.Fatalf("seed %d, %s, read %+v: %d rows served, %d by the definition; the first difference at row %d:\n  definition: %v\n  served:     %v",
		w.seed, label, q, len(got), len(want), first, wr, gr)
}

// checkAll is the read that names no session (the sweeper's): the
// backlog of every session the seed made, held to the definitions of them
// all, paged.
func (w *genWorld) checkAll(label string, tracked map[string]bool) {
	w.t.Helper()
	ctx := context.Background()
	var want []refRow
	for _, session := range *w.all {
		ref := w.reference(session)
		pending := w.undelivered(session, ref, tracked[session])
		for _, r := range ref {
			if pending[r.Pos] {
				want = append(want, r)
			}
		}
	}
	sort.Slice(want, func(i, j int) bool { return want[i].Pos < want[j].Pos })
	limits := []int{0, 4}
	if w.full {
		limits = []int{0, 1, 4}
	}
	for _, limit := range limits {
		var all []domain.StreamEntry
		after := int64(0)
		for {
			got, err := w.s.StreamBacklog(ctx, domain.StreamQuery{After: after, Limit: limit})
			require.NoError(w.t, err, "seed %d, %s", w.seed, label)
			w.reads++
			all = append(all, got...)
			if limit == 0 || len(got) < limit {
				break
			}
			after = got[len(got)-1].Pos
		}
		w.same(label+", every session, limit "+fmt.Sprint(limit), domain.StreamQuery{Limit: limit}, want, all)
	}
}

// the stream bindings the generator adds while the session runs
func (w *genWorld) instance(session, aid, key string, binds ...domain.Binding) {
	w.t.Helper()
	a := genAgent(session, aid, "", true)
	a.Name, a.InstanceKey = domain.InstanceName("inst", key), key
	a.DefinitionURN = "care:inst:1"
	boot := domain.Message{ID: id("boot"), SessionID: session, ToAgent: aid, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}
	_, created, err := w.s.EnsureRootInstance(context.Background(), domain.RootInstance{Agent: a, Definition: "inst", Boot: boot, Bindings: binds}, w.now())
	require.NoError(w.t, err, "seed %d", w.seed)
	require.True(w.t, created)
	w.commit(aid, nil, w.sends(1)...)
}

// one seed: a session of three roots (R and Q exposed, P internal) and a
// supervisor G, R's exposed child E and internal child N, E's exposed child
// EE; turns of one actor each, with rows of every audience, a typed
// binding for some seeds, an instance with a subscription made with
// history, an instance with a forest binding of the lowest id, a closed
// child that bounces, a timer withdrawn; then a fork in the middle, both
// sides going on; then the close, its archive imported whole and as a
// prefix.
func testStreamPrevGenerated(t *testing.T, s BindingsStore) {
	StreamPrevOnSeeds(t, s, []int{1}, false)
}

// StreamPrevOnSeeds is the generated case on the given seeds. The contract
// suite runs seed 1 (every shape but a typed binding) with the trimmed matrix
// of reads, on every store but one that skips it by name (RunSkipping:
// SQLite's, which costs seconds there under the race detector, and holds
// the shapes that were wrong in two cheap hand-written cases, streamprevhand.go);
// a store's integration run calls it with the seeds it names and, with full,
// the whole matrix of reads.
func StreamPrevOnSeeds(t *testing.T, s BindingsStore, seeds []int, full bool) {
	ctx := context.Background()
	var everything []string
	for _, seed := range seeds {
		w := &genWorld{t: t, s: s, r: &genRand{s: uint64(seed)*7919 + 17}, seed: seed, full: full, all: &everything, delivered: map[string]map[int64]bool{}}
		session := sid("care", fmt.Sprintf("gen%d", seed))
		name := func(n string) string { return beside(session, fmt.Sprintf("g%d-%s", seed, n)) }
		bid := func(n string) string { return beside(session, fmt.Sprintf("g%d-%s", seed, n)) }
		R, Q, P, G := name("r"), name("q"), name("p"), name("g")
		E, N, EE := name("e"), name("n"), name("ee")
		roots := []domain.Agent{genAgent(session, R, "", true), genAgent(session, Q, "", true), genAgent(session, P, "", false), genAgent(session, G, "", false)}
		roots[3].Modules = map[string]json.RawMessage{domain.ModuleSupervisor: raw(`{}`)}
		roots[3].Granted = domain.RootGrants(roots[3], domain.AgentDef{})
		bootOf := func(to string) domain.Message {
			return domain.Message{ID: beside(session, "boot-"+to), SessionID: session, ToAgent: to, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}
		}
		var typed []domain.Binding
		if seed%3 == 0 {
			// a typed binding of R's subtree to Q's stream, its id below every other
			typed = append(typed, domain.Binding{ID: bid("a-typed"), Session: session,
				Source: domain.BindingSource{Kind: domain.BindActor, Actor: R, Descendants: true}, Types: []string{"line", domain.HeardType("ping")},
				Target: domain.BindingTarget{Stream: Q}, Made: domain.MadeByDefinition})
		}
		require.NoError(t, s.CreateSession(ctx, domain.Session{ID: session, EntryAgent: R, Status: domain.SessionRunning, CreatedAt: T0(),
			Definition: domain.Definition{App: "care", Release: "1.0.0", Build: "b1"}}, roots,
			[]domain.Message{bootOf(R), bootOf(Q), bootOf(P), bootOf(G)}, typed))
		w.add(session)
		spawn := func(parent string, c domain.Agent) {
			w.commit(parent, nil, domain.SpawnSend(c, domain.Message{ID: beside(session, "boot-"+c.ID), SessionID: session, ToAgent: c.ID, FromAgent: parent,
				Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}))
		}
		for _, a := range []string{R, Q, P, G} {
			w.commit(a, nil)
		}
		spawn(R, genAgent(session, E, R, true))
		spawn(R, genAgent(session, N, R, false))
		spawn(E, genAgent(session, EE, E, true))
		w.commit(N, nil)
		w.commit(EE, nil)

		live := []string{R, Q, P, E, N, EE}
		timers := map[string][]string{}
		var forkFrom string
		var forkAt int64
		step := func(i int) {
			a := live[w.r.n(len(live))]
			sends := w.sends(i)
			var withdraw []string
			switch {
			case w.r.n(9) == 0:
				wid := fmt.Sprintf("g%d-timer-%d", seed, i)
				sends = append(sends, domain.Send{To: domain.Address(a), Type: string(domain.KindWake), Body: raw(`{"kind":"call_timeout"}`), At: T0().Add(48 * time.Hour), ID: wid})
				timers[a] = append(timers[a], wid)
			case len(timers[a]) > 0 && w.r.n(3) == 0:
				withdraw, timers[a] = timers[a][:1], timers[a][1:]
			}
			if !w.commit(a, withdraw, sends...) {
				return
			}
			if w.r.n(5) == 0 {
				// the supervisor writes on a root's stream: a row of another actor's outbox
				root := []string{R, Q}[w.r.n(2)]
				ra, err := s.GetAgent(ctx, root)
				require.NoError(t, err)
				w.commit(G, nil, domain.OutboxSend(domain.OutboxEvent{AgentID: root, Epoch: ra.Epoch, Kind: "reply", Payload: raw(fmt.Sprintf(`{"by":"supervisor","n":%d}`, i))}))
			}
			if w.r.n(3) == 0 {
				w.mark(session, 1+w.r.n(6))
			}
		}
		const turns = 70
		for i := 1; i <= turns; i++ {
			step(i)
			switch i {
			case 24:
				w.check("before the subscription", session, true)
				// made with history: it sorts before every stream binding but the typed one, so E's and EE's old rows move to Q's stream
				w.instance(session, name("i1"), "i1", domain.Binding{ID: bid("b-sub"), Session: session,
					Source: domain.BindingSource{Kind: domain.BindActor, Actor: E, Descendants: true}, Target: domain.BindingTarget{Stream: Q}, Made: domain.MadeByDefinition})
				live = append(live, name("i1"))
				w.check("after the subscription", session, true)
			case 35:
				// a closed child: what is sent to it comes back as a message, never an outbox row
				_, err := s.KillSubtree(ctx, N, w.now())
				require.NoError(t, err)
				live = slices.DeleteFunc(live, func(x string) bool { return x == N })
				w.commit(R, nil, domain.Send{To: domain.Address(N), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"gone"}`)}, genOut("reply", i, domain.ForAll))
				w.check("after a bounce", session, true)
			case 40:
				// the fork point: the end of a write in the middle of the run
				es, err := s.LedgerSince(ctx, session, 0, 0)
				require.NoError(t, err)
				var points []int64
				for _, e := range es {
					if e.ForkPoint {
						points = append(points, e.Pos)
					}
				}
				require.NotEmpty(t, points)
				forkFrom, forkAt = session, points[len(points)*2/3]
			case 46:
				w.instance(session, name("i2"), "i2", domain.Binding{ID: bid("a-forest"), Session: session,
					Source: domain.BindingSource{Kind: domain.BindForest, Actor: name("i2"), Descendants: true}, Target: domain.BindingTarget{Stream: name("i2")}, Made: domain.MadeByDefinition})
				live = append(live, name("i2"))
				w.check("after the forest binding", session, true)
			}
		}
		w.check("the whole run", session, true)

		// a fork: the origin's prefix, prev across the fork point on both sides
		fork := func(from string, at int64, tag string) string {
			cmd := domain.ForkCmd{From: from, At: at, NewID: beside(from, fmt.Sprintf("g%d-%s", seed, tag)), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
			ags, err := s.ListAgents(ctx, from)
			require.NoError(t, err)
			for _, a := range ags {
				cmd.AgentIDs[a.ID] = beside(cmd.NewID, "f-"+unplaced(a.ID))
			}
			bs, err := s.ListBindings(ctx, from)
			require.NoError(t, err)
			for _, b := range bs {
				cmd.BindingIDs[b.ID] = beside(cmd.NewID, "f-"+unplaced(b.ID))
			}
			_, err = s.ForkSession(ctx, cmd, w.now())
			require.NoError(t, err, "seed %d: fork of %s at %d", seed, from, at)
			w.add(cmd.NewID)
			return cmd.NewID
		}
		forked := fork(forkFrom, forkAt, "fork")
		w.check("a fork", forked, false)
		w.check("the origin after a fork", session, true)
		// both sides go on past the fork point
		ags, err := s.ListAgents(ctx, forked)
		require.NoError(t, err)
		for i := range 12 {
			w.commit(ags[w.r.n(len(ags))].ID, nil, w.sends(1000+i)...)
			step(turns + 1 + i)
		}
		w.check("a fork gone on", forked, false)
		w.check("the origin gone on", session, true)
		w.checkAll("the sweeper's read", map[string]bool{session: true})

		// the close: its outcome row on the entry actor, then an archive of
		// it imported whole and as a prefix
		if true { // every seed closes: the close's outcome row is an outbox writer
			closeSession(t, s, session, w.now())
			w.check("closed", session, true)
			arc := archiveFrom(t, s, session)
			cmd := importCmd(arc)
			_, err = s.ImportSession(ctx, cmd, w.now())
			require.NoError(t, err, "seed %d: import", seed)
			w.add(cmd.NewID)
			w.check("an import", cmd.NewID, false)
			var ends []int64
			for _, e := range arc.Entries {
				if e.ForkPoint && e.Pos <= arc.Head {
					ends = append(ends, e.Pos)
				}
			}
			if len(ends) > 2 {
				prefix, err := arc.Prefix(ends[len(ends)/2])
				require.NoError(t, err)
				pcmd := importCmd(prefix)
				_, err = s.ImportSession(ctx, pcmd, w.now())
				require.NoError(t, err, "seed %d: import of a prefix", seed)
				w.add(pcmd.NewID)
				w.check("an import of a prefix", pcmd.NewID, false)
				// the imported session goes on
				for _, id := range pcmd.AgentIDs {
					w.commit(id, nil, w.sends(2000)...)
				}
				w.check("an import gone on", pcmd.NewID, false)
			}
		}
		t.Logf("seed %d: %d checks, %d reads equal to the definition; rows by binding over the checks %v", seed, w.checks, w.reads, w.rows)
	}
}
