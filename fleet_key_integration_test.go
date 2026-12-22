//go:build integration

package arbor_test

import (
	"context"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
	secretspg "github.com/loaapp/arbor/secrets/store/postgres"
	secretssqlite "github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
)

// The fleet's first boot on a real secret plane (docs/2026-11-11-design-identity.md
// §9.2, docs/configuration-model.md §7): two nodes on one empty database,
// each with a secret store of its own over it as two machines of a fleet
// hold, both making the environment scope's wrapped key at once (each
// having read that none exists), then both writing fleet-key.active at
// once. One key of each wins; both nodes come up with it.

// raceGate holds the first write a match admits from each of n stores
// until all n have arrived, then lets them all go.
type raceGate struct {
	match func(r secrets.Record, prev int) bool

	mu      sync.Mutex
	n       int
	arrived int
	open    chan struct{}
	answers []error // what the store answered each write the gate held
}

func newRaceGate(n int, match func(secrets.Record, int) bool) *raceGate {
	return &raceGate{match: match, n: n, open: make(chan struct{})}
}

// arrive counts one store's write and waits for the others' (a hang guard
// of 20s, the wait of a gate that is never opened).
func (g *raceGate) arrive() error {
	g.mu.Lock()
	g.arrived++
	if g.arrived == g.n {
		close(g.open)
	}
	g.mu.Unlock()
	select {
	case <-g.open:
		return nil
	case <-time.After(20 * time.Second):
		return domain.Unavailable("the race's gate never opened", nil)
	}
}

// answered records what the store answered a write the gate held.
func (g *raceGate) answered(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.answers = append(g.answers, err)
}

// outcome is the held writes' answers: how many landed, and the codes of
// those that did not.
func (g *raceGate) outcome() (landed int, refused []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, err := range g.answers {
		if err == nil {
			landed++
		} else {
			refused = append(refused, domain.CodeOf(err))
		}
	}
	return landed, refused
}

// held is how many writes the gate held.
func (g *raceGate) held() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.arrived
}

// gatedStore is one node's secret store: its first write each gate
// matches waits at the gate.
type gatedStore struct {
	secrets.Store

	gates  []*raceGate
	mu     sync.Mutex
	passed map[*raceGate]bool
}

func newGatedStore(s secrets.Store, gates ...*raceGate) *gatedStore {
	return &gatedStore{Store: s, gates: gates, passed: map[*raceGate]bool{}}
}

func (s *gatedStore) Write(ctx context.Context, r secrets.Record, prev int) error {
	var held []*raceGate
	for _, g := range s.gates {
		if !g.match(r, prev) {
			continue
		}
		s.mu.Lock()
		first := !s.passed[g]
		s.passed[g] = true
		s.mu.Unlock()
		if first {
			if err := g.arrive(); err != nil {
				return err
			}
			held = append(held, g)
		}
	}
	err := s.Store.Write(ctx, r, prev)
	for _, g := range held {
		g.answered(err)
	}
	return err
}

// watchingStore is a gatedStore over a store that tells of every change
// (Postgres's notify), the watch passed through so the node's chain runs
// it as it would on the store alone.
type watchingStore struct {
	*gatedStore
	w secrets.Watcher
}

func (s watchingStore) Watch(ctx context.Context) (<-chan secrets.Change, error) {
	return s.w.Watch(ctx)
}

// goTB is a test's handle for a goroutine that is not the test's: a fatal
// failure is recorded and ends the goroutine alone (runtime.Goexit), the
// test failing when it ends.
type goTB struct{ testing.TB }

func (g goTB) Fatal(args ...any) { g.Error(args...); runtime.Goexit() }
func (g goTB) Fatalf(format string, args ...any) {
	g.Errorf(format, args...)
	runtime.Goexit()
}
func (g goTB) FailNow() { g.Fail(); runtime.Goexit() }

// Two nodes starting at once on one empty SQLite file or Postgres
// database: the environment scope's key is made by both at once and one
// write wins, the loser reading the winner's; the fleet's key likewise.
// Both nodes come up, agree on the kid, hold one environment key and one
// active fleet key, and each reads the fleet key the other's cipher
// sealed.
func TestTwoNodesMakeTheEnvironmentKeyAtOnceOnARealStore(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) (secrets.Store, secrets.Store){
		"sqlite": func(t *testing.T) (secrets.Store, secrets.Store) {
			path := filepath.Join(t.TempDir(), "arbor.db")
			side := func() secrets.Store {
				k := arbortest.OpenSQLite(t, path)
				t.Cleanup(func() { _ = k.DB().Close() })
				s, err := secretssqlite.New(k.DB())
				require.NoError(t, err)
				return s
			}
			return side(), side()
		},
		"postgres": func(t *testing.T) (secrets.Store, secrets.Store) {
			first := integtest.NewPool(t, pgAdminURL)
			second, err := pgxpool.NewWithConfig(context.Background(), first.Config())
			require.NoError(t, err)
			t.Cleanup(second.Close)
			a, err := secretspg.New(context.Background(), first)
			require.NoError(t, err)
			b, err := secretspg.New(context.Background(), second)
			require.NoError(t, err)
			return a, b
		},
	} {
		t.Run(name, func(t *testing.T) {
			rawA, rawB := open(t)
			envKey := newRaceGate(2, func(r secrets.Record, prev int) bool {
				return r.Kind == secrets.KindKey && r.Scope == domain.EnvScope() && prev == 0
			})
			active := newRaceGate(2, func(r secrets.Record, _ int) bool {
				return r.Kind == secrets.KindNode && r.Scope == domain.EnvScope() && r.Name == "fleet-key.active"
			})
			wrap := func(s secrets.Store) secrets.Store {
				g := newGatedStore(s, envKey, active)
				if w, ok := s.(secrets.Watcher); ok {
					return watchingStore{gatedStore: g, w: w}
				}
				return g
			}
			storeA, storeB := wrap(rawA), wrap(rawB)

			iss := arbortest.ServeIssuer(t, issuerBody)
			coord := memory.NewCoordinationStore()
			shared := func(id string) []arbortest.Option {
				return []arbortest.Option{arbortest.WithArborOptions(arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)),
					arbortest.WithConfig(func(c *arbor.Config) { c.NodeID = id })}
			}
			// The environment key is made on the boot's path (the token
			// source's probe of the cipher at its build), so a node's boot
			// waits at the gate for the other's: the two start at once.
			var a, b *arbortest.Node
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); a = fleetNode(goTB{t}, iss, storeA, shared("node-a")...) }()
			go func() { defer wg.Done(); b = fleetNode(goTB{t}, iss, storeB, shared("node-b")...) }()
			wg.Wait()
			require.NotNil(t, a, "node a came up")
			require.NotNil(t, b, "node b came up")

			ka, kb := awaitClientKid(t, a), awaitClientKid(t, b)
			assert.Equal(t, ka, kb, "one key for the fleet")
			assert.Equal(t, 2, envKey.held(), "both nodes wrote the environment key at once")
			assert.Equal(t, 2, active.held(), "both nodes wrote the active fleet key at once")
			for what, g := range map[string]*raceGate{"the environment key": envKey, "fleet-key.active": active} {
				landed, refused := g.outcome()
				assert.Equal(t, 1, landed, "%s: one write of the two lands", what)
				assert.Equal(t, []string{secrets.CodeVersion}, refused, "%s: the other is refused as a version conflict", what)
			}

			keysAt, err := rawA.List(a.Ctx, secrets.Filter{Scope: domain.EnvScope(), Kind: secrets.KindKey})
			require.NoError(t, err)
			require.Len(t, keysAt, 1, "one environment key")
			assert.Equal(t, "v1", keysAt[0].Name)
			assert.Equal(t, 1, keysAt[0].Version)

			held, err := arbor.FleetKeys(a.App.SecretPlane).List(a.Ctx)
			require.NoError(t, err)
			require.Len(t, held, 1, "the loser deleted its own")
			assert.Equal(t, ka, held[0].Kid)
			assert.True(t, held[0].Active)

			for _, n := range []*arbortest.Node{a, b} {
				k, err := arbor.FleetKeys(n.App.SecretPlane).Active(n.Ctx)
				require.NoError(t, err, "%s reads the fleet key", n.App.Cfg.NodeID)
				assert.Equal(t, ka, k.Kid, n.App.Cfg.NodeID)
			}
		})
	}
}
