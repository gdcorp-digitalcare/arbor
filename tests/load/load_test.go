//go:build load

package load_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// pgAdminURL is the embedded Postgres the Postgres configurations make
// their databases on, one server for the run (store/integtest).
var pgAdminURL string

func TestMain(m *testing.M) {
	if statementsOn(os.Getenv) {
		// the statements' statistics are a library the server preloads:
		// only a run that asks for them starts the server with it
		_ = os.Setenv(integtest.PostgresParamsEnv, "shared_preload_libraries=pg_stat_statements;pg_stat_statements.track=all")
	}
	integtest.RunWithPostgres(m, func(url string) { pgAdminURL = url })
}

func configs() []config {
	pg := "store: embedded Postgres 17.5 (fergusstrange/embedded-postgres, its default configuration: fsync and synchronous_commit on) on this machine, a fresh database per measurement, each node's own pool, its size LOAD_PG_POOL's or, unset, pgx's default (max(4, CPUs) connections); the size in force is in the Method notes"
	valkey := valkeyConfig(pg)
	return []config{
		{name: "sqlite", notes: []string{
			"store: SQLite (modernc, WAL, synchronous NORMAL, one connection) on a file in the test's temp directory",
			"ephemeral: the memory store (the local profile's); artifacts: the memory store",
		}, nodes: func(t *testing.T, latency time.Duration) []*arbortest.Node {
			coord := arbortest.OpenSQLite(t, "")
			return []*arbortest.Node{node(t, "node-sqlite", latency,
				arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil))}
		}},
		valkey,
		pgValkeyConfig(pg),
	}
}

// pgValkeyConfig is ONE node on Postgres with the stream store a real
// Valkey. A configuration on miniredis measured the stand-in, not the node
// (K-68: 33 turns a second where a real Valkey gave 1,086), so none is kept.
func pgValkeyConfig(pg string) config {
	var facts *streamFacts
	c := config{name: "postgres-valkey", needs: integtest.ValkeyEnv,
		notes: []string{pg, "ephemeral: ONE real Valkey server, the one node's client of it built by arbor.OpenStores", "artifacts: the memory store"}}
	c.stream = func() *streamFacts { return facts }
	c.nodes = func(t *testing.T, latency time.Duration) []*arbortest.Node {
		vk := integtest.StartValkey(t)
		facts = describeValkey(t, vk)
		pools := nodePools(t, 1)
		st, err := arbor.OpenStores(context.Background(), arbor.Config{Store: "memory", Ephemeral: "redis:" + vk.Addr()})
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close(context.Background()) })
		return []*arbortest.Node{node(t, "node-postgres-valkey", latency, arbor.WithStores(coordinationOn(t, pools[0]), st.Ephemeral, memory.NewArtifactStore(), nil))}
	}
	return c
}

// nodePools makes n Postgres pools on ONE fresh database, one for each
// node (the nodes of a configuration share the database and not a pool),
// each at LOAD_PG_POOL connections at most, or at pgx's default when it is
// unset (a pool is lazy: the connections open as the drive asks for them).
func nodePools(t *testing.T, n int) []*pgxpool.Pool {
	t.Helper()
	size, err := pgPoolSize(os.Getenv)
	require.NoError(t, err)
	var opts []integtest.PoolOption
	if size > 0 {
		opts = append(opts, integtest.WithMaxConns(size))
	}
	with := func(i int) []integtest.PoolOption {
		return append(append([]integtest.PoolOption(nil), opts...), traceClaimDue(i))
	}
	pools := []*pgxpool.Pool{integtest.NewPool(t, pgAdminURL, with(0)...)}
	for len(pools) < n {
		pools = append(pools, integtest.NewSiblingPool(t, pools[0], with(len(pools))...))
	}
	return pools
}

// coordinationOn is the Postgres coordination store on a node's pool.
func coordinationOn(t *testing.T, pool *pgxpool.Pool) domain.CoordinationStore {
	t.Helper()
	cs, err := postgres.NewCoordinationStore(context.Background(), pool)
	require.NoError(t, err)
	return cs
}

// valkeyConfig is two nodes on one Postgres with the stream store ONE real
// Valkey server: started by integtest.StartValkey (loopback, its data
// under the test's temp directory, ended by its pid when the test ends),
// each node with its OWN client of it, built by the node's own constructor
// (arbor.OpenStores with Ephemeral "redis:<addr>": openRedis, so the
// options are the production node's, not a copy). OpenStores also opens the
// coordination and artifact stores the Config names; those are asked for
// the memory store and dropped (the node's own are the Postgres pool's and
// the shared artifact store), so only the Redis client of each is used.
func valkeyConfig(pg string) config {
	var facts *streamFacts
	c := config{name: "two-nodes-valkey", needs: integtest.ValkeyEnv,
		notes: []string{pg + "; both nodes on the one database, each with its own pool",
			"ephemeral: ONE real Valkey server (see the stream store line), both nodes on it, each with its own client",
			"artifacts: one memory store both nodes share (as a bucket would be)", "sessions: opened alternately through each node's API; either node claims any session's turns"}}
	c.stream = func() *streamFacts { return facts }
	c.nodes = func(t *testing.T, latency time.Duration) []*arbortest.Node {
		vk := integtest.StartValkey(t)
		facts = describeValkey(t, vk)
		pools := nodePools(t, 2)
		ephemeral := func() domain.EphemeralStore {
			st, err := arbor.OpenStores(context.Background(), arbor.Config{Store: "memory", Ephemeral: "redis:" + vk.Addr()})
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close(context.Background()) })
			return st.Ephemeral
		}
		arts := memory.NewArtifactStore()
		one := node(t, "node-one", latency, arbor.WithStores(coordinationOn(t, pools[0]), ephemeral(), arts, nil))
		two := node(t, "node-two", latency, arbor.WithStores(coordinationOn(t, pools[1]), ephemeral(), arts, nil))
		return []*arbortest.Node{one, two}
	}
	return c
}

// describeValkey asks the server what it is and how it runs: its version
// string (INFO server), its persistence settings as the harness started it
// (CONFIG GET save, appendonly: the harness's args are --save "" and
// --appendonly no), and says what the client is.
func describeValkey(t *testing.T, vk *integtest.ValkeyNode) *streamFacts {
	t.Helper()
	ctx := context.Background()
	c := vk.Client()
	info, err := c.Info(ctx, "server").Result()
	require.NoError(t, err)
	field := func(name string) string {
		for _, l := range strings.Split(info, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(l), name+":"); ok {
				return v
			}
		}
		return ""
	}
	version := "valkey_version " + field("valkey_version") + " (redis_version " + field("redis_version") + " as it reports itself), server mode " + field("redis_mode")
	if field("valkey_version") == "" {
		version = "redis_version " + field("redis_version") + ", server mode " + field("redis_mode")
	}
	conf := func(name string) string {
		kv, err := c.ConfigGet(ctx, name).Result()
		require.NoError(t, err)
		return kv[name]
	}
	save, aof := conf("save"), conf("appendonly")
	persistence := fmt.Sprintf("save=%q, appendonly=%q", save, aof)
	if save == "" && aof == "no" {
		persistence += ": persistence off, no snapshots and no append-only file, nothing is written to disk"
	}
	head := fmt.Sprintf("one real server on loopback (127.0.0.1) on the same machine as the nodes and the driver, %s; persistence as the harness starts it (--save \"\" --appendonly no) and the server reports it: %s", version, persistence)
	return &streamFacts{Head: head, Notes: []string{
		"ephemeral: " + head,
		"the nodes' client of it, each its own, built by the node's own constructor (arbor.OpenStores, external.go openRedis: not a copy), with the options external.go states: MaxRetries -1 (no command is sent again), DialerRetries 1, DialTimeout 2s, ReadTimeout 5s, WriteTimeout 5s, ContextTimeoutEnabled, two pools: the commands' at 10 connections a CPU and the blocking reads' own at the node's --redis-readers (256 by default); the server is single-node, which the client asks (INFO cluster) and finds",
	}}
}

// env is a list setting of the run (LOAD_CONFIGS=sqlite,postgres-valkey), or def.
func env(name string, def []string) []string {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	return strings.Split(v, ",")
}

// waitQuiet waits until nothing else runs that would disturb a
// measurement (others), re-checking every 15s, and fails after an hour.
func waitQuiet(t *testing.T) {
	t.Helper()
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for i := 0; ; i++ {
		busy := others()
		if len(busy) == 0 {
			return
		}
		if i >= 240 {
			t.Fatalf("the machine never went quiet:\n%s", strings.Join(busy, "\n"))
		}
		t.Logf("waiting for the machine to be quiet:\n%s", strings.Join(busy, "\n"))
		<-tick.C
	}
}

// TestLoad runs the measurements (make load): every configuration at
// every load, at once and with the model's fixed latency, each run
// LOAD_RUNS times (default 2), on nodes booted fresh for each, checking
// before each that the machine is quiet; the day's report is written under
// LOAD_OUT (default docs/load). LOAD_CONFIGS, LOAD_SESSIONS, LOAD_TURNS,
// LOAD_LATENCIES and LOAD_RUN_FROM narrow or extend the run.
func TestLoad(t *testing.T) {
	out := os.Getenv("LOAD_OUT")
	if out == "" {
		out = filepath.Join("..", "..", "docs", "load")
	}
	_, err := pgPoolSize(os.Getenv)
	require.NoError(t, err)
	turns, err := strconv.Atoi(env("LOAD_TURNS", []string{"20"})[0])
	require.NoError(t, err)
	runs, err := strconv.Atoi(env("LOAD_RUNS", []string{"2"})[0])
	require.NoError(t, err)
	from, err := strconv.Atoi(env("LOAD_RUN_FROM", []string{"1"})[0])
	require.NoError(t, err)
	var sessions []int
	for _, s := range env("LOAD_SESSIONS", []string{"10", "50", "200"}) {
		n, err := strconv.Atoi(s)
		require.NoError(t, err)
		sessions = append(sessions, n)
	}
	var latencies []time.Duration
	for _, s := range env("LOAD_LATENCIES", []string{"0", "200ms"}) {
		if s == "0" {
			latencies = append(latencies, 0)
			continue
		}
		d, err := time.ParseDuration(s)
		require.NoError(t, err)
		latencies = append(latencies, d)
	}
	want := map[string]bool{}
	for _, c := range env("LOAD_CONFIGS", nil) {
		want[c] = true
	}
	chosen, leftOut, err := selectConfigs(configs(), want, os.Getenv)
	require.NoError(t, err)
	host := loadMachine() + "; " + runtime.Version() + ", GOMAXPROCS " + strconv.Itoa(runtime.GOMAXPROCS(0))
	for _, cfg := range chosen {
		for _, latency := range latencies {
			for _, n := range sessions {
				for run := from; run < from+runs; run++ {
					l := load{cfg: cfg, sessions: n, turns: turns, latency: latency, run: run}
					t.Run(strings.ReplaceAll(l.label(), " ", "_"), func(t *testing.T) {
						waitQuiet(t)
						res := measureRun(t, l, host)
						problems := res.problems(l)
						extra := map[string]string{}
						if res.Stream != nil {
							extra["stream_store"] = res.Stream.Head
						}
						if res.PgPool != "" {
							extra["pg_pool"] = res.PgPool
						}
						require.NoError(t, recordWith(out, time.Now(), leftOut, Run{Config: cfg.name, Sessions: n, Turns: turns, LatencyMS: latency.Milliseconds(), Run: run, Report: res.Report,
							Machine: loadMachine(), Outbox: res.Outbox, Notices: res.Notices, Found: res.Found, Problems: problems, Extra: extra, Time: timeTable(res.Report, res.Tool), Chain: res.Chain, RedisPools: res.RedisPools, PgPools: res.PgPools, Statements: res.Statements}))
						// after the record, so a failed run is in the day's report
						if msg := failure(l, res.Report, problems); msg != "" {
							t.Error(msg)
						}
					})
				}
			}
		}
	}
}
