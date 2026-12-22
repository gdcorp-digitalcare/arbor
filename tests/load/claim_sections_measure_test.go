//go:build measure

package load_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/telemetry"
)

// K-56's measure: how long each section of a node's claim lock was held
// (from the lock taken to the lock let go), how long it waited for it (from
// the call to the lock taken), and for the poll the pause from its Lock call
// to its Unlock, on the nodes of a load run. Built under the measure tag; the
// report goes to the test's log and, appended, to LOAD_OUT/k56-sections.txt.
type claimObserver struct {
	mu       sync.Mutex
	hold     map[string][]float64 // ms, by node and section
	wait     map[string][]float64
	pause    map[string][]float64 // call to let go
	nodeName []string
	nodes    []*arbortest.Node
	polls    []pollSample
	from, to time.Time // the drive's window (begin, end)
}

// pollSample is one poll's pause: when its Lock was called, the wait for
// the lock (the drain of the readers) and the part it held it.
type pollSample struct {
	at         time.Time
	wait, hold float64
	node       int // the node's index among the observed nodes (its pool's, nodePools)
}

// claimDueCalls are the claim_due_agents statements each node's pool ran
// (traceClaimDue), by the pool's index: when each started and how long it
// took, from its send to its rows read.
var claimDueCalls = struct {
	sync.Mutex
	by map[int][]claimDueCall
}{by: map[int][]claimDueCall{}}

type claimDueCall struct {
	at time.Time
	ms float64
}

// traceClaimDue times the claim_due_agents statement (the poll's ClaimDue)
// on pool i through pgx's query tracer, so the poll's held part is told
// apart into the statement and the poll's decisions.
func traceClaimDue(i int) integtest.PoolOption {
	return func(c *pgxpool.Config) { c.ConnConfig.Tracer = claimDueTracer{pool: i} }
}

type claimDueTracer struct{ pool int }

type claimDueStart struct{}

func (claimDueTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "claim_due_agents(") {
		return context.WithValue(ctx, claimDueStart{}, time.Now())
	}
	return ctx
}

func (tr claimDueTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	start, ok := ctx.Value(claimDueStart{}).(time.Time)
	if !ok {
		return
	}
	claimDueCalls.Lock()
	claimDueCalls.by[tr.pool] = append(claimDueCalls.by[tr.pool], claimDueCall{at: start, ms: claimMS(time.Since(start))})
	claimDueCalls.Unlock()
}

// begin and end mark the drive, so the polls made while the load runs can be
// told from those before and after it.
func (o *claimObserver) begin() { o.mu.Lock(); o.from = time.Now(); o.mu.Unlock() }
func (o *claimObserver) end()   { o.mu.Lock(); o.to = time.Now(); o.mu.Unlock() }

// seedIdle writes n idle actors, one a session of the app "seed", through
// the store's own CreateSession: running, unleased, no message at all, so
// nothing is due and the poll's ClaimDue reads them without claiming one.
func seedIdle(n *arbortest.Node, count int) {
	at := n.Clock.Now()
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("idle%06d", i)
		root := id + "-root"
		ag := domain.Agent{ID: root, SessionID: id, DefinitionURN: "seed:root:1", Status: domain.AgentRunning, State: []byte(`{}`),
			MaxLifetimeAt: at.Add(30 * 24 * time.Hour), CreatedAt: at}
		if err := n.App.Stores.Coord.CreateSession(n.Ctx, domain.Session{ID: id, EntryAgent: root, Status: domain.SessionRunning, CreatedAt: at,
			Definition: domain.Definition{App: "seed", Release: "1.0.0", Build: "b1"}}, []domain.Agent{ag}, nil, nil); err != nil {
			panic(fmt.Sprintf("seed idle actor %d: %v", i, err))
		}
	}
}

func observeClaims(nodes []*arbortest.Node) *claimObserver {
	if v := os.Getenv("LOAD_EXTRA_ACTORS"); v != "" {
		if c, err := strconv.Atoi(v); err == nil {
			seedIdle(nodes[0], c)
		}
	}
	o := &claimObserver{nodes: nodes, hold: map[string][]float64{}, wait: map[string][]float64{}, pause: map[string][]float64{}}
	for i, n := range nodes {
		i := i
		name := n.App.Cfg.NodeID
		o.nodeName = append(o.nodeName, name)
		n.App.Node.ObserveClaimSections(func(section string) (func(), func()) {
			key := section
			start := time.Now()
			var got time.Time
			return func() {
					got = time.Now()
					o.mu.Lock()
					o.wait[key] = append(o.wait[key], claimMS(got.Sub(start)))
					o.mu.Unlock()
				}, func() {
					end := time.Now()
					o.mu.Lock()
					o.hold[key] = append(o.hold[key], claimMS(end.Sub(got)))
					o.pause[key] = append(o.pause[key], claimMS(end.Sub(start)))
					if key == "poll" {
						o.polls = append(o.polls, pollSample{at: start, wait: claimMS(got.Sub(start)), hold: claimMS(end.Sub(got)), node: i})
					}
					o.mu.Unlock()
				}
		})
	}
	return o
}

func claimMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func claimStats(xs []float64) (n int, mean, p50, p99, max float64) {
	n = len(xs)
	if n == 0 {
		return
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	sum := 0.0
	for _, x := range s {
		sum += x
	}
	at := func(q float64) float64 { return s[int(math.Min(float64(n-1), math.Ceil(q*float64(n))-1))] }
	return n, sum / float64(n), at(0.5), at(0.99), s[n-1]
}

// report writes what was seen, with the machine's load average now and the
// actors in the database (actors, -1: not counted).
func (o *claimObserver) report(t *testing.T, l load, actors int) {
	loadAvg := "unread"
	if out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output(); err == nil {
		loadAvg = strings.TrimSpace(string(out))
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "claim sections, %s; nodes %v; actors in the database %d; load average at the end %s\n", l.label(), o.nodeName, actors, loadAvg)
	for _, s := range []string{"next", "claim", "poll"} {
		hn, hm, h50, h99, hmax := claimStats(o.hold[s])
		_, wm, w50, w99, wmax := claimStats(o.wait[s])
		_, pm, p50, p99, pmax := claimStats(o.pause[s])
		fmt.Fprintf(&b, "  %-5s n=%d  held ms: mean %.3f p50 %.3f p99 %.3f max %.3f | waited ms: mean %.3f p50 %.3f p99 %.3f max %.3f | call to let go ms: mean %.3f p50 %.3f p99 %.3f max %.3f\n",
			s, hn, hm, h50, h99, hmax, wm, w50, w99, wmax, pm, p50, p99, pmax)
	}
	// the polls made while the drive ran, the drain (the wait for the
	// readers) and the held part (ClaimDue and its decisions) apart
	var drain, held, whole []float64
	for _, p := range o.polls {
		if !o.from.IsZero() && !p.at.Before(o.from) && (o.to.IsZero() || p.at.Before(o.to)) {
			drain = append(drain, p.wait)
			held = append(held, p.hold)
			whole = append(whole, p.wait+p.hold)
		}
	}
	// the held part told apart: the claim_due_agents statement that ran
	// inside it on the poll's node, and the rest (the poll's decisions); a
	// held part with no statement had no free slot
	claimDueCalls.Lock()
	var stmt, decide []float64
	none := 0
	for _, p := range o.polls {
		if o.from.IsZero() || p.at.Before(o.from) || (!o.to.IsZero() && !p.at.Before(o.to)) {
			continue
		}
		from := p.at.Add(time.Duration(p.wait * float64(time.Millisecond)))
		to := from.Add(time.Duration(p.hold * float64(time.Millisecond)))
		found := false
		for _, c := range claimDueCalls.by[p.node] {
			if !c.at.Before(from) && !c.at.After(to) {
				stmt = append(stmt, c.ms)
				decide = append(decide, math.Max(0, p.hold-c.ms))
				found = true
				break
			}
		}
		if !found {
			none++
		}
	}
	claimDueCalls.Unlock()
	fmt.Fprintf(&b, "  poll in the drive, held with no ClaimDue statement seen on its pool (no free slot, or a store not on nodePools) n=%d\n", none)
	for _, x := range []struct {
		name string
		v    []float64
	}{{"drain", drain}, {"held", held}, {"pause", whole}, {"held: ClaimDue's statement", stmt}, {"held: the rest (decisions)", decide}} {
		n, mean, p50, p99, max := claimStats(x.v)
		fmt.Fprintf(&b, "  poll in the drive, %-5s n=%d mean %.3f p50 %.3f p99 %.3f max %.3f ms\n", x.name, n, mean, p50, p99, max)
	}
	// the wait from a message's due instant to its turn's start, by route
	// (arbor.runtime.wake.duration_seconds), the nodes' own histogram
	if ms, err := readNodeMetrics(o.nodes[0].Ctx, o.nodes); err == nil {
		type acc struct {
			count   uint64
			sum     float64
			bounds  []float64
			buckets []uint64
		}
		by := map[string]*acc{}
		for _, one := range ms {
			for _, m := range one {
				if m.Name != telemetry.MetricRuntimeWakeTime {
					continue
				}
				a := by[m.Attributes["turn.via"]]
				if a == nil {
					a = &acc{bounds: m.Bounds, buckets: make([]uint64, len(m.Buckets))}
					by[m.Attributes["turn.via"]] = a
				}
				a.count += m.Count
				a.sum += m.Value
				for i, c := range m.Buckets {
					if i < len(a.buckets) {
						a.buckets[i] += c
					}
				}
			}
		}
		var vias []string
		for v := range by {
			vias = append(vias, v)
		}
		sort.Strings(vias)
		at := func(a *acc, q float64) float64 { // the upper bound of the bucket the quantile falls in
			want := uint64(math.Ceil(q * float64(a.count)))
			var run uint64
			for i, c := range a.buckets {
				run += c
				if run >= want {
					if i < len(a.bounds) {
						return a.bounds[i] * 1000
					}
					return math.Inf(1)
				}
			}
			return math.Inf(1)
		}
		for _, v := range vias {
			a := by[v]
			if a.count == 0 {
				continue
			}
			fmt.Fprintf(&b, "  wake by %-15s n=%d mean %.3f ms, p50 <= %.3f ms, p99 <= %.3f ms (the nodes' arbor.runtime.wake.duration_seconds, buckets)\n", v, a.count, a.sum/float64(a.count)*1000, at(a, 0.5), at(a, 0.99))
		}
	}
	t.Log("\n" + b.String())
	if out := os.Getenv("LOAD_OUT"); out != "" {
		_ = os.MkdirAll(out, 0o755)
		f, err := os.OpenFile(filepath.Join(out, "k56-sections.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString(b.String())
			_ = f.Close()
		}
	}
}
