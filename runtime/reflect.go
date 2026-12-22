package runtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Reflection snapshots what the node is and what it hosts right now: every
// resident with its state (in a turn, idle, or held) and its phase on the
// wake path (with the end of its hold while it holds), the actors lingering
// toward a claim and those being released, the lease count, how many turns
// are in flight, and how many sessions the residents span. It holds the
// node lock only to copy the tables.
func (n *Node) Reflection() domain.NodeReflection {
	n.mu.Lock()
	r := domain.NodeReflection{
		ID: n.cfg.NodeID, Seen: n.d.Clock.Now(), StartedAt: n.startedAt,
		Version: n.cfg.Version, Hostname: n.cfg.Hostname,
		Residents: make([]domain.NodeResident, 0, len(n.residents)),
		Config:    n.Effective(),
		Stores:    n.storesShown(),
		Coding:    n.cfg.Coding,
		SDKTypes:  n.cfg.SDKTypes,
		Placer:    n.cfg.Placer,
	}
	sessions := map[string]bool{}
	for _, res := range n.residents {
		state := domain.ResidentIdle
		switch {
		case res.turn:
			state = domain.ResidentTurn
			r.InFlight++
		case res.held:
			state = domain.ResidentHeld
		}
		sessions[res.session] = true
		nr := domain.NodeResident{
			AgentID: res.id, SessionID: res.session, DefinitionURN: res.urn, Epoch: res.epoch, State: state, Phase: res.shown(),
		}
		if !res.lost && !res.until.IsZero() {
			until := res.until
			nr.Until = &until
		}
		r.Residents = append(r.Residents, nr)
	}
	for id := range n.pending {
		r.Lingering = append(r.Lingering, id)
	}
	for id := range n.releasing {
		r.Releasing = append(r.Releasing, id)
	}
	if n.clockRead {
		ms := n.clockOffset.Milliseconds()
		r.ClockOffsetMS = &ms
	}
	r.Backlog = n.backlog // replaced whole by each sweep, never written in place
	n.mu.Unlock()
	sort.Strings(r.Lingering)
	sort.Strings(r.Releasing)
	if n.d.Circuits != nil {
		r.Circuits = n.d.Circuits()
	}
	if n.d.Issuer != nil {
		r.Issuer = n.d.Issuer()
	}
	if n.d.StoreWait != nil {
		r.StoreWait = n.d.StoreWait()
	}
	if n.d.Followers != nil {
		r.Followers = n.d.Followers()
	}
	if n.d.Books != nil {
		r.Books = n.d.Books()
	}
	if n.d.Typecheck != nil {
		r.Typecheck = n.d.Typecheck()
	}
	// the fixed warnings (the root decides them at boot, raised from the
	// run's start) and then the live ones, each with its own since
	var live []domain.NodeWarning
	if n.d.LiveWarnings != nil {
		live = n.d.LiveWarnings()
	}
	r.Warnings = domain.MergeWarnings(n.cfg.Warnings, live, r.StartedAt)
	sort.Slice(r.Residents, func(i, j int) bool { return r.Residents[i].AgentID < r.Residents[j].AgentID })
	r.Claims = len(r.Residents)
	r.Sessions = len(sessions)
	return r
}

// reflect reads the fleet's settings (Deps.Tunables) and writes the node's
// reflection into the fleet hash at start and every ReflectInterval,
// refreshing the hash's TTL to ten intervals each time; on shutdown it
// removes the node's field so a clean stop disappears from the fleet at
// once (a crash goes stale, then expires).
func (n *Node) reflect(ctx context.Context, tick <-chan time.Time) {
	defer n.wg.Done()
	// The next tick is armed before each write (the first by Run), so
	// whoever sees a write (the reflected hook) knows the following one is
	// already scheduled.
	n.refreshKnobs(ctx)
	n.sampleMetrics(ctx)
	n.probeStores(ctx)
	n.storeWaitEvents()
	n.writeReflection(ctx)
	for {
		select {
		case <-ctx.Done():
			if n.d.Fleet == nil {
				return
			}
			bg := context.WithoutCancel(ctx)
			if err := n.d.Fleet.HashDel(bg, domain.FleetKey(), n.cfg.NodeID, n.d.Clock.Now()); err != nil {
				n.d.Logger.DebugContext(ctx, "fleet reflection not removed", slog.Any("error", err))
			}
			return
		case <-tick:
			tick = n.loopTimer(loopReflect, n.cfg.ReflectInterval)
			n.refreshKnobs(ctx)
			n.sampleMetrics(ctx)
			n.probeStores(ctx)
			n.storeWaitEvents()
			n.writeReflection(ctx)
			n.pass(loopReflect, nil)
		}
	}
}

// ReflectObserver is the tests' seam: a Deps.ReflectTimers source that also
// implements it is told once at the end of each reflect pass's reflection
// write (the node's start and every tick), whether the write was made,
// refused or skipped, so a harness knows the pass is done. A source that does
// not implement it is used as before, and a real node has none.
type ReflectObserver interface{ Reflected() }

func (n *Node) writeReflection(ctx context.Context) {
	if o, ok := n.d.ReflectTimers.(ReflectObserver); ok {
		defer o.Reflected()
	}
	if n.d.Fleet == nil {
		if n.hooks.reflected != nil {
			n.hooks.reflected()
		}
		return
	}
	r := n.Reflection()
	r.Metrics = n.metricsSnapshot(r.Seen)
	raw, err := json.Marshal(r)
	if err != nil {
		n.d.Logger.WarnContext(ctx, "encode fleet reflection", slog.Any("error", err))
		return
	}
	if err := n.d.Fleet.HashSet(ctx, domain.FleetKey(), n.cfg.NodeID, string(raw), 10*n.cfg.ReflectInterval, r.Seen); err != nil {
		n.d.Logger.WarnContext(ctx, "write fleet reflection", slog.Any("error", err))
		return
	}
	if n.hooks.reflected != nil {
		n.hooks.reflected()
	}
}

// sampleMetrics records the residents gauge per definition, then samples
// the process and the in-memory metric store (Deps.Metrics) at the
// node's now.
func (n *Node) sampleMetrics(ctx context.Context) {
	if n.d.Metrics == nil {
		return
	}
	counts := map[telemetry.Dims]int{}
	n.mu.Lock()
	for _, res := range n.residents {
		counts[n.dims(res.urn)]++
	}
	n.mu.Unlock()
	n.d.Metrics.Residents(ctx, counts)
	if err := n.d.Metrics.Sample(ctx, n.d.Clock.Now()); err != nil {
		n.d.Logger.DebugContext(ctx, "metrics not sampled", slog.Any("error", err))
	}
}

// metricsSnapshot is the node's account of its instruments for the
// reflection: every window of telemetry.MetricWindows(), encoded flat
// (telemetry.EncodeMetricSamples); nil without the in-memory metric store.
func (n *Node) metricsSnapshot(now time.Time) map[string]float64 {
	if n.d.Metrics == nil {
		return nil
	}
	var out map[string]float64
	for _, w := range telemetry.MetricWindows() {
		samples := MetricSamples(n.d.Metrics.Window(now.Add(-w.D)))
		if len(samples) == 0 {
			continue
		}
		if out == nil {
			out = map[string]float64{}
		}
		telemetry.EncodeMetricSamples(w.Name, samples, out)
	}
	return out
}

// MetricSamples converts the telemetry store's window into the domain's
// samples (what the views and the reflection read).
func MetricSamples(ws []telemetry.WindowStat) []telemetry.MetricSample {
	out := make([]telemetry.MetricSample, 0, len(ws))
	for _, w := range ws {
		s := telemetry.MetricSample{Name: w.Name, Kind: string(w.Kind), Attrs: w.Attributes, Value: w.Value, Sum: w.Sum}
		if w.Kind == telemetry.KindHistogram {
			s.Bounds = w.Bounds
			s.Buckets = make([]float64, len(w.Buckets))
			for i, c := range w.Buckets {
				s.Buckets[i] = float64(c)
			}
		}
		out = append(out, s)
	}
	return out
}
