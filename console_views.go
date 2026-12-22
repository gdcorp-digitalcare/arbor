package arbor

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/auth"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	outmod "github.com/loaapp/arbor/module/outbound"
	qualitymod "github.com/loaapp/arbor/module/quality"
	schedmod "github.com/loaapp/arbor/module/schedules"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The console views' wiring (docs/2026-11-08-design-console-views.md §3, usecase/env_views.go):
// the model circuits the breaker's state-change hook pushes into the node's
// reflection, the store probes the node runs on its reflect tick, and the
// modules' reads the attention view composes.

// circuitBoard is this node's model circuits that are not closed, each
// since it left closed: fed by the breaker's OnChange, read by the
// reflection (runtime.Deps.Circuits).
type circuitBoard struct {
	clock domain.Clock
	mu    sync.Mutex
	open  map[string]domain.NodeCircuit
}

func newCircuitBoard(clock domain.Clock) *circuitBoard {
	return &circuitBoard{clock: clock, open: map[string]domain.NodeCircuit{}}
}

// changed records key's move to state.
func (b *circuitBoard) changed(key, state string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if state == "closed" {
		delete(b.open, key)
		return
	}
	c, ok := b.open[key]
	if !ok {
		c = domain.NodeCircuit{Key: key, Since: b.clock.Now()}
	}
	c.State = state
	b.open[key] = c
}

// list is the circuits not closed, by key.
func (b *circuitBoard) list() []domain.NodeCircuit {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]domain.NodeCircuit, 0, len(b.open))
	for _, c := range b.open {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// storeProbes is a ping per store the node runs on (st), each named by the
// backend the root opened (opened, before any decorator): the coordination
// store's a one-row listing, the ephemeral store's a read of a key no one
// writes, the artifact store's a stat of a blob no one stores (not found is
// an answer); addresses says where each is (Config.storeAddresses), nil
// for stores handed in.
func storeProbes(st, opened Stores, addresses map[string]string, clock domain.Clock) []runtime.StoreProbe {
	backend := map[string]string{}
	for _, s := range storageSources(opened, clock) {
		backend[s.StorageKind()] = s.StorageBackend()
	}
	eph := "redis"
	if _, ok := opened.Ephemeral.(*memory.EphemeralStore); ok {
		eph = "memory"
	}
	var out []runtime.StoreProbe
	if st.Coord != nil {
		out = append(out, runtime.StoreProbe{Kind: domain.StoreCoordination, Backend: backend[telemetry.StorageDatabase], Address: addresses[domain.StoreCoordination], Ping: func(ctx context.Context) error {
			_, err := st.Coord.FindSessions(ctx, domain.SessionFilter{Limit: 1})
			return err
		}})
	}
	if st.Ephemeral != nil {
		out = append(out, runtime.StoreProbe{Kind: domain.StoreEphemeral, Backend: eph, Address: addresses[domain.StoreEphemeral], Ping: func(ctx context.Context) error {
			_, _, err := st.Ephemeral.Get(ctx, domain.Key{Session: "fleet", Name: "probe"}, clock.Now())
			return err
		}})
	}
	if st.Artifacts != nil {
		out = append(out, runtime.StoreProbe{Kind: domain.StoreArtifact, Backend: backend[telemetry.StorageBlobs], Address: addresses[domain.StoreArtifact], Ping: func(ctx context.Context) error {
			_, err := st.Artifacts.Stat(ctx, "probe", "probe")
			if domain.HasCode(err, "not_found") {
				return nil
			}
			return err
		}})
	}
	return out
}

// deadLetters is the outbound module's dead letters as the attention view
// reads them.
func deadLetters(m *outmod.Module) func(context.Context, time.Time) ([]usecase.DeadLetterGroup, error) {
	return func(ctx context.Context, since time.Time) ([]usecase.DeadLetterGroup, error) {
		gs, err := m.DeadLetters(ctx, since)
		if err != nil {
			return nil, err
		}
		out := make([]usecase.DeadLetterGroup, 0, len(gs))
		for _, g := range gs {
			out = append(out, usecase.DeadLetterGroup{App: g.App, Ingress: g.Ingress, Count: g.Count, Sessions: g.Sessions, FirstAt: g.FirstAt, LastAt: g.LastAt, LastError: g.LastError, LastStatus: g.LastStatus})
		}
		return out, nil
	}
}

// failingSchedules is the schedules module's failing streaks as the
// attention view reads them.
func failingSchedules(m *schedmod.Module) func(context.Context) ([]usecase.FailingSchedule, error) {
	return func(ctx context.Context) ([]usecase.FailingSchedule, error) {
		ss, err := m.Failing(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]usecase.FailingSchedule, 0, len(ss))
		for _, s := range ss {
			out = append(out, usecase.FailingSchedule{App: s.App, Name: s.Name, Streak: s.Count, Since: s.Since, LastAt: s.LastAt, LastError: s.LastError, Attempts: s.Attempts})
		}
		return out, nil
	}
}

// sessionGrades is the quality module's grades on a session as view/ledger
// reads them: every eval's grades of the session, with the eval's
// threshold, in an order that is a function of the set alone
// (gradeOrder), never of when a grade was matched or stored.
func sessionGrades(m *qualitymod.Module) func(context.Context, string, string) ([]usecase.LedgerGrade, error) {
	return func(ctx context.Context, app, session string) ([]usecase.LedgerGrade, error) {
		evals, err := m.ListEvals(ctx, app)
		if err != nil {
			return nil, err
		}
		var all []orderedGrade
		for _, e := range evals {
			gs, err := m.ListGrades(ctx, app, e.Name, qualitymod.GradeFilter{Session: session})
			if err != nil {
				return nil, err
			}
			for _, g := range gs {
				th := e.Threshold
				all = append(all, orderedGrade{source: g.Source.Key(), g: usecase.LedgerGrade{Eval: g.Eval, Version: g.Version, Actors: g.Slice.Actors, FromPos: g.Slice.From, ToPos: g.Slice.To, Value: g.Value, Threshold: &th,
					ID: g.Key(), At: g.At, Source: &usecase.LedgerGradeSource{Kind: g.Source.Kind, Run: g.Source.Run, RunKind: g.Source.RunKind, Probe: g.Source.Probe, Monitor: g.Source.Monitor}}})
			}
		}
		sort.Slice(all, func(i, j int) bool { return gradeOrder(all[i], all[j]) })
		out := make([]usecase.LedgerGrade, 0, len(all))
		for _, x := range all {
			out = append(out, x.g)
		}
		return out, nil
	}
}

// orderedGrade is a grade as view/ledger reads it with its source's key
// (qualitymod.GradeSource.Key), the last of what orders it.
type orderedGrade struct {
	g      usecase.LedgerGrade
	source string
}

// gradeOrder is the order the views (and the activity walk's judge, which
// places grades in the order given) read a session's grades in: the
// window's first position ascending, then the eval's name ascending, then
// the grade's key descending, field by field (the key is the session, the
// version, the window's first position and the source: Grade.Key), so the
// later version of an eval at one position reads first, by its number (10
// after 9 is read before it), then the source's key descending. Within a
// session the key is unique for an eval, so the order is total: a function
// of the set of grades, never of matched_at or of a store's listing (a
// regrade that moves only matched_at moves nothing).
func gradeOrder(a, b orderedGrade) bool {
	switch {
	case a.g.FromPos != b.g.FromPos:
		return a.g.FromPos < b.g.FromPos
	case a.g.Eval != b.g.Eval:
		return a.g.Eval < b.g.Eval
	case a.g.Version != b.g.Version:
		return a.g.Version > b.g.Version
	}
	return a.source > b.source
}

// accessConfig is the authorizer's configuration as views/settings reads
// it: every audience the table names (anonymous with them) resolved to
// its scopes.
func accessConfig(t auth.ScopeTable, flagged map[domain.Audience][]string, builtIn bool) usecase.EnvAccessConfig {
	out := usecase.EnvAccessConfig{Operators: append([]domain.Audience{}, t.Operators...), Flagged: flagged, Resolved: map[domain.Audience][]string{}, BuiltIn: builtIn}
	for _, a := range append(t.Audiences(), domain.AudienceAnonymous) {
		out.Resolved[a] = t.Scopes(domain.Identity{Audience: a, Subject: "view"})
	}
	return out
}

// schemaKeys counts the settings schema's leaf keys.
func schemaKeys(w *domain.SettingsWalk) int {
	var count func([]catalog.SchemaField) int
	count = func(fs []catalog.SchemaField) int {
		n := 0
		for _, f := range fs {
			if len(f.Fields) == 0 {
				n++
			} else {
				n += count(f.Fields)
			}
		}
		return n
	}
	return count(catalog.SettingsSchema(w))
}

// qualitySpend is the quality module's spend by component over a window,
// as an app's view/spend reads it (the hub's).
func qualitySpend(m *qualitymod.Module) func(context.Context, string, string) ([]usecase.QualityComponentSpend, error) {
	return func(ctx context.Context, app, window string) ([]usecase.QualityComponentSpend, error) {
		hub, err := m.HubView(ctx, app, window)
		if err != nil {
			return nil, err
		}
		out := make([]usecase.QualityComponentSpend, 0, len(hub.Spend))
		for _, c := range hub.Spend {
			out = append(out, usecase.QualityComponentSpend{Name: c.Component, SpentMicros: c.Micros, PriorMicros: c.PriorMicros})
		}
		return out, nil
	}
}

// sessionQuality is the quality module's reading of a session, as the
// session's view/quality hands it.
func sessionQuality(m *qualitymod.Module) func(context.Context, string, string, map[string]string) (json.RawMessage, error) {
	return func(ctx context.Context, app, session string, labels map[string]string) (json.RawMessage, error) {
		v, err := m.SessionView(ctx, app, session, labels)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, domain.Internal("encode the session's quality", err)
		}
		return raw, nil
	}
}

// WithEnvironmentName names the environment the node serves: the name the
// console's views carry in their heads (views/home's head.name, and env on
// every other view's head), since the node knows no environment of its own
// (the CLI's --env and the console's are theirs).
func WithEnvironmentName(name string) Option { return func(d *Deps) { d.EnvName = name } }
