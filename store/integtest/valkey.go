package integtest

// A real Valkey (Redis-compatible) server for the ephemeral store's tests
// (docs/2026-11-15-plan-redis-store-on-a-real-server.md, step 1): one
// server, or a cluster of three primaries on loopback, started from a binary
// the environment names (ValkeyEnv), each on a port chosen free at start, its
// data and log under the test's own temp directory, ended by its pid when the
// test ends. A machine with no binary skips (RequireValkey), or fails where
// RequireValkeyEnv says one must be there, and nothing
// here names a path.
//
// What the harness waits on: a server is ready when it has logged that it
// accepts connections (a blocking read of its output, no poll); a cluster is
// formed when every node answers CLUSTER INFO with state ok, all slots
// assigned, three known nodes, and every node reports the same slot map (a
// poll of the server's own answer, paced by a ticker and bounded by a hang
// guard, no sleep).

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	arborredis "github.com/loaapp/arbor/store/redis"
)

// ValkeyEnv names the server binary (a path to valkey-server, 7.2 or later)
// the real-server tests run. Unset, they skip.
const ValkeyEnv = "ARBOR_VALKEY_SERVER"

// valkeyGuard bounds every wait on a server: a hang guard, never a pause.
const valkeyGuard = 30 * time.Second

// convergePace is the interval of the poll that waits for a cluster to
// agree on its slots.
const convergePace = 25 * time.Millisecond

// startAttemptsValkey is how many times a server is started, each on newly
// picked ports, when the start fails (a port taken between the pick and the
// bind).
const startAttemptsValkey = 4

// RequireValkeyEnv, set to a true value ("1" or "true", any case), turns the
// absence of ValkeyEnv into a failure: where a runner is known to have a
// server (CI's integration job), a real-server suite that would have skipped
// fails, saying what it found, so a dropped step cannot leave every suite
// skipped under a green job. Unset, an absent server skips as before. Any
// other non-empty value is a typo and fails every caller, as tooltest refuses
// an unknown name, so a typo cannot turn the rule off.
const RequireValkeyEnv = "ARBOR_REQUIRE_VALKEY"

// valkeyDecision is RequireValkey's rule, pure: server is ValkeyEnv's value,
// require RequireValkeyEnv's. It answers skip (the test skips, with the reason
// in fatal) or a non-empty fatal (the test fails), else the server is run.
// The named binary's existence is the caller's check.
func valkeyDecision(server, require string) (skip bool, fatal string) {
	req := false
	switch strings.ToLower(strings.TrimSpace(require)) {
	case "":
	case "1", "true":
		req = true
	default:
		return false, fmt.Sprintf("%s=%q is not a true value (use 1 or true; unset it to let a missing server skip)", RequireValkeyEnv, require)
	}
	if server != "" {
		return false, ""
	}
	if req {
		return false, fmt.Sprintf("%s=%s: a Valkey server must be present here, and %s is unset: no Valkey binary to run a real server from", RequireValkeyEnv, require, ValkeyEnv)
	}
	return true, fmt.Sprintf("%s is unset: no Valkey binary to run a real server from (%s=1 makes this a failure)", ValkeyEnv, RequireValkeyEnv)
}

// RequireValkey is the binary's path. Where ValkeyEnv is unset it skips the
// test visibly, unless RequireValkeyEnv is true (CI's integration job), when
// it fails saying what it found; a ValkeyEnv naming a missing file fails
// either way.
func RequireValkey(t testing.TB) string {
	t.Helper()
	bin := os.Getenv(ValkeyEnv)
	skip, msg := valkeyDecision(bin, os.Getenv(RequireValkeyEnv))
	if msg != "" {
		if skip {
			t.Skip(msg)
		}
		t.Fatal(msg)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("%s names %q: %v", ValkeyEnv, bin, err)
	}
	return bin
}

// pickPorts picks n ports free at this moment on 127.0.0.1. The listeners
// are held until all are picked, so the n are distinct. (A cluster node's
// bus port is picked the same way and given with --cluster-port: the
// default, port+10000, is out of range for the ports an operating system
// hands out above 55535, which macOS's are.)
func pickPorts(n int) ([]int, error) {
	var held []net.Listener
	defer func() {
		for _, l := range held {
			_ = l.Close()
		}
	}()
	var ports []int
	for tries := 0; len(ports) < n; tries++ {
		if tries > 200 {
			return nil, errors.New("no free port pair found")
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		p := l.Addr().(*net.TCPAddr).Port
		held = append(held, l)
		ports = append(ports, p)
	}
	return ports, nil
}

// ValkeyNode is one server process: its port, its data directory, and the
// pid it runs as. Start and Kill may be called again (a restart keeps the
// port and the directory).
type ValkeyNode struct {
	t       testing.TB
	bin     string
	Dir     string
	Port    int
	BusPort int // a cluster node's bus
	Cluster bool

	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{} // closed when the process has exited and been waited for
}

// Addr is the node's host:port.
func (n *ValkeyNode) Addr() string { return "127.0.0.1:" + strconv.Itoa(n.Port) }

// PID is the running process's pid, 0 when none.
func (n *ValkeyNode) PID() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cmd == nil || n.cmd.Process == nil {
		return 0
	}
	return n.cmd.Process.Pid
}

// Running says whether the process has not exited.
func (n *ValkeyNode) Running() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.done == nil {
		return false
	}
	select {
	case <-n.done:
		return false
	default:
		return true
	}
}

func (n *ValkeyNode) args() []string {
	a := []string{
		"--port", strconv.Itoa(n.Port),
		"--bind", "127.0.0.1",
		"--dir", n.Dir,
		"--save", "", // no snapshots on a schedule; SHUTDOWN SAVE keeps data across a stop
		"--appendonly", "no",
		"--protected-mode", "no",
		"--enable-debug-command", "yes",
		"--logfile", "", // standard output, which the harness reads
	}
	if n.Cluster {
		a = append(a, "--cluster-enabled", "yes", "--cluster-port", strconv.Itoa(n.BusPort), "--cluster-config-file", "nodes.conf", "--cluster-node-timeout", "5000")
	}
	return a
}

// Start runs the server and returns once it has logged that it accepts
// connections (after loading what its directory holds). A process that
// exits first (a port taken) is an error.
func (n *ValkeyNode) Start() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.done != nil {
		select {
		case <-n.done:
		default:
			return errors.New("valkey node already running")
		}
	}
	cmd := exec.Command(n.bin, n.args()...)
	cmd.Dir = n.Dir
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	ready := make(chan struct{})
	logf, _ := os.OpenFile(filepath.Join(n.Dir, "valkey.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	go func() {
		defer close(done)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		signalled := false
		for sc.Scan() {
			line := sc.Text()
			if logf != nil {
				fmt.Fprintln(logf, line)
			}
			if !signalled && strings.Contains(line, "Ready to accept connections") {
				signalled = true
				close(ready)
			}
		}
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait() // after every read of the pipe
		if logf != nil {
			_ = logf.Close()
		}
	}()
	select {
	case <-ready:
	case <-done:
		return fmt.Errorf("valkey on port %d exited before it was ready (log %s)", n.Port, filepath.Join(n.Dir, "valkey.log"))
	case <-time.After(valkeyGuard):
		_ = cmd.Process.Kill()
		<-done
		return fmt.Errorf("valkey on port %d was not ready within %s", n.Port, valkeyGuard)
	}
	n.cmd, n.done = cmd, done
	return nil
}

// Kill ends the process by its pid and waits for it: a crash, nothing
// saved. A node that is not running is left as it is.
func (n *ValkeyNode) Kill() {
	n.mu.Lock()
	cmd, done := n.cmd, n.done
	n.mu.Unlock()
	if cmd == nil || done == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	_ = cmd.Process.Kill()
	<-done
}

// Shutdown stops the server with its own SHUTDOWN SAVE (what it held is
// written to its directory, to be there when Start runs it again) and waits
// for the process by its pid; a server that does not go is killed.
func (n *ValkeyNode) Shutdown() {
	n.mu.Lock()
	done := n.done
	n.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	c := goredis.NewClient(&goredis.Options{Addr: n.Addr(), MaxRetries: -1})
	// the server closes the connection instead of answering: an error is the answer
	_ = c.Do(context.Background(), "SHUTDOWN", "SAVE").Err()
	_ = c.Close()
	select {
	case <-done:
	case <-time.After(valkeyGuard):
		n.Kill()
	}
}

// Client is a client of this node alone, closed when the test ends.
func (n *ValkeyNode) Client(opts ...func(*goredis.Options)) *goredis.Client {
	o := &goredis.Options{Addr: n.Addr()}
	for _, f := range opts {
		f(o)
	}
	c := goredis.NewClient(o)
	n.t.Cleanup(func() { _ = c.Close() })
	return c
}

func newValkeyNode(t testing.TB, bin string, port int, cluster bool) *ValkeyNode {
	return &ValkeyNode{t: t, bin: bin, Dir: t.TempDir(), Port: port, Cluster: cluster}
}

// StartValkey starts one server for the test and ends it, by pid, when the
// test ends. It skips without ValkeyEnv.
func StartValkey(t testing.TB) *ValkeyNode {
	t.Helper()
	bin := RequireValkey(t)
	var last error
	for attempt := 1; attempt <= startAttemptsValkey; attempt++ {
		ports, err := pickPorts(1)
		require.NoError(t, err)
		n := newValkeyNode(t, bin, ports[0], false)
		if err := n.Start(); err != nil {
			last = err
			continue
		}
		t.Cleanup(n.Kill)
		return n
	}
	t.Fatalf("valkey did not start (%d attempts): %v", startAttemptsValkey, last)
	return nil
}

// ValkeyCluster is three primaries on loopback holding the 16,384 slots in
// three ranges.
type ValkeyCluster struct {
	t     testing.TB
	Nodes []*ValkeyNode
	// Polls is how many rounds of reads the last wait for the cluster to
	// converge took.
	Polls int
}

// Addrs are the nodes' addresses.
func (c *ValkeyCluster) Addrs() []string {
	var a []string
	for _, n := range c.Nodes {
		a = append(a, n.Addr())
	}
	return a
}

// Client is a cluster client over the three nodes, closed when the test
// ends.
func (c *ValkeyCluster) Client(opts ...func(*goredis.ClusterOptions)) *goredis.ClusterClient {
	o := &goredis.ClusterOptions{Addrs: c.Addrs()}
	for _, f := range opts {
		f(o)
	}
	rc := goredis.NewClusterClient(o)
	c.t.Cleanup(func() { _ = rc.Close() })
	return rc
}

// StartValkeyCluster starts three cluster-mode servers, joins them and
// gives each a third of the slots, and returns once every node says the
// cluster is ok and they agree on the slot map. Every node is ended by its
// pid when the test ends. It skips without ValkeyEnv.
func StartValkeyCluster(t testing.TB) *ValkeyCluster {
	t.Helper()
	bin := RequireValkey(t)
	var last error
	for attempt := 1; attempt <= startAttemptsValkey; attempt++ {
		ports, err := pickPorts(6)
		require.NoError(t, err)
		c := &ValkeyCluster{t: t}
		ok := true
		for i := 0; i < 3; i++ {
			n := newValkeyNode(t, bin, ports[i], true)
			n.BusPort = ports[3+i]
			if err := n.Start(); err != nil {
				last = err
				ok = false
				break
			}
			c.Nodes = append(c.Nodes, n)
		}
		if !ok {
			for _, n := range c.Nodes {
				n.Kill()
			}
			continue
		}
		for _, n := range c.Nodes {
			t.Cleanup(n.Kill)
		}
		require.NoError(t, c.form(context.Background()))
		return c
	}
	t.Fatalf("valkey cluster did not start (%d attempts): %v", startAttemptsValkey, last)
	return nil
}

func (c *ValkeyCluster) form(ctx context.Context) error {
	ranges := [][2]int{{0, 5460}, {5461, 10922}, {10923, 16383}}
	clients := make([]*goredis.Client, len(c.Nodes))
	for i, n := range c.Nodes {
		clients[i] = n.Client(func(o *goredis.Options) { o.MaxRetries = -1 })
		if err := clients[i].ClusterAddSlotsRange(ctx, ranges[i][0], ranges[i][1]).Err(); err != nil {
			return fmt.Errorf("addslotsrange on %s: %w", n.Addr(), err)
		}
	}
	for _, n := range c.Nodes[1:] {
		if err := clients[0].Do(ctx, "CLUSTER", "MEET", "127.0.0.1", n.Port, n.BusPort).Err(); err != nil {
			return fmt.Errorf("meet %s: %w", n.Addr(), err)
		}
	}
	return c.WaitConverged(ctx)
}

// WaitConverged returns once every node reports cluster_state:ok, 16,384
// slots assigned and ok, three known nodes, and all nodes report the same
// slot map: a loop of reads of the servers' own answers, bounded by a hang
// guard, with no pause between them.
func (c *ValkeyCluster) WaitConverged(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, valkeyGuard)
	defer cancel()
	clients := make([]*goredis.Client, len(c.Nodes))
	for i, n := range c.Nodes {
		clients[i] = goredis.NewClient(&goredis.Options{Addr: n.Addr(), MaxRetries: -1})
	}
	defer func() {
		for _, cl := range clients {
			_ = cl.Close()
		}
	}()
	c.Polls = 0
	var why string
	tick := time.NewTicker(convergePace)
	defer tick.Stop()
	for {
		c.Polls++
		ok, w := c.convergedOnce(ctx, clients)
		if ok {
			return nil
		}
		why = w
		select {
		case <-ctx.Done():
			return fmt.Errorf("the cluster did not converge within %s after %d rounds: %s", valkeyGuard, c.Polls, why)
		case <-tick.C:
		}
	}
}

func (c *ValkeyCluster) convergedOnce(ctx context.Context, clients []*goredis.Client) (bool, string) {
	var maps [][]string
	for i, cl := range clients {
		info, err := cl.ClusterInfo(ctx).Result()
		if err != nil {
			return false, fmt.Sprintf("node %d: %v", i, err)
		}
		for _, want := range []string{"cluster_state:ok", "cluster_slots_assigned:16384", "cluster_slots_ok:16384", "cluster_known_nodes:3"} {
			if !strings.Contains(info, want) {
				return false, fmt.Sprintf("node %d lacks %s", i, want)
			}
		}
		slots, err := cl.ClusterSlots(ctx).Result()
		if err != nil {
			return false, fmt.Sprintf("node %d: %v", i, err)
		}
		var m []string
		for _, s := range slots {
			if len(s.Nodes) == 0 {
				return false, "a range with no node"
			}
			m = append(m, fmt.Sprintf("%d-%d=%s", s.Start, s.End, s.Nodes[0].ID))
		}
		maps = append(maps, m)
	}
	for i := 1; i < len(maps); i++ {
		if !reflect.DeepEqual(maps[0], maps[i]) {
			return false, fmt.Sprintf("node %d's slot map differs from node 0's", i)
		}
	}
	if len(maps[0]) != 3 {
		return false, fmt.Sprintf("%d slot ranges, want 3", len(maps[0]))
	}
	return true, ""
}

// Shutdown stops every node with SHUTDOWN SAVE and waits for each process.
func (c *ValkeyCluster) Shutdown() {
	for _, n := range c.Nodes {
		n.Shutdown()
	}
}

// Restart starts every stopped node again on its port and directory (its
// nodes.conf and snapshot are there) and waits for the cluster to converge.
func (c *ValkeyCluster) Restart(ctx context.Context) error {
	for _, n := range c.Nodes {
		if n.Running() {
			continue
		}
		if err := n.Start(); err != nil {
			return err
		}
	}
	return c.WaitConverged(ctx)
}

// ---- the store over a real server -----------------------------------------

var valkeyPrefix atomic.Int64

// NewValkeyStore is the Redis EphemeralStore over rdb under a prefix of its
// own (the cases of one suite share one server and none sees another's
// keys). With bridge true the store is wrapped by a ValkeyClockBridge.
func NewValkeyStore(t testing.TB, rdb goredis.UniversalClient, bridge bool) domain.EphemeralStore {
	t.Helper()
	s := arborredis.NewEphemeralStore(rdb, fmt.Sprintf("t%d", valkeyPrefix.Add(1)))
	if !bridge {
		return s
	}
	return NewValkeyBridge(s, rdb)
}

// NewValkeyStoreWithReaders is NewValkeyStore over two clients as the node
// builds its store: commands for everything but a blocking read, readers for
// that. admin is a client of the bridge's own (its clock sync and its count
// of blocked clients), which the pools under test never share, so that
// asking the server takes no connection of either. The clock bridge is
// always on.
func NewValkeyStoreWithReaders(t testing.TB, commands, readers, admin goredis.UniversalClient) domain.EphemeralStore {
	t.Helper()
	s := arborredis.NewEphemeralStoreWithReaders(commands, readers, fmt.Sprintf("t%d", valkeyPrefix.Add(1)))
	return NewValkeyBridge(s, admin)
}

// NewValkeyBridge wraps a store (built elsewhere, as a node builds its own)
// in a clock bridge that reaches the server through rdb.
func NewValkeyBridge(s *arborredis.EphemeralStore, rdb goredis.UniversalClient) domain.EphemeralStore {
	return &ValkeyClockBridge{EphemeralStore: s, store: s, rdb: rdb, tracked: map[string]struct{}{}}
}

// ValkeyClockBridge carries the synthetic now the suites pass to a server
// that keeps real time. When now moves forward by d, every key the store
// has written is asked its remaining life by the server (PTTL), and a key
// whose life is at most d is expired by the server (PEXPIREAT in the past:
// the server deletes it, as it does an expired key) while any other has its
// life shortened by d (PEXPIRE): the server's own TTL stays the truth the
// store's PTTL reads back, shifted by the synthetic time that passed. No
// wait. Real time that passes meanwhile only makes a key expire earlier, by
// the milliseconds between two calls; the suites' margins are seconds.
type ValkeyClockBridge struct {
	domain.EphemeralStore
	store *arborredis.EphemeralStore
	rdb   goredis.UniversalClient

	mu      sync.Mutex
	last    time.Time
	tracked map[string]struct{}
}

func (b *ValkeyClockBridge) track(k domain.Key) {
	b.mu.Lock()
	b.tracked[b.store.PhysicalKey(k)] = struct{}{}
	b.mu.Unlock()
}

// KeyCount is how many of the keys this store has written the server still
// holds (EXISTS on each, since the server is shared by every case: its DBSIZE
// would count others'); ephemeraltest.Counter. A key the server expired is
// not there, by the server's own expiry.
func (b *ValkeyClockBridge) KeyCount() (int, error) {
	b.mu.Lock()
	keys := make([]string, 0, len(b.tracked))
	for k := range b.tracked {
		keys = append(keys, k)
	}
	b.mu.Unlock()
	n := 0
	for _, k := range keys {
		c, err := b.rdb.Exists(context.Background(), k).Result()
		if err != nil {
			return 0, err
		}
		n += int(c)
	}
	return n, nil
}

func (b *ValkeyClockBridge) sync(ctx context.Context, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.last = now
		return nil
	}
	if !now.After(b.last) {
		return nil
	}
	d := now.Sub(b.last)
	b.last = now
	for k := range b.tracked {
		pttl, err := b.rdb.PTTL(ctx, k).Result()
		if err != nil {
			return err
		}
		if pttl <= 0 { // gone (-2) or no expiry (-1)
			continue
		}
		if d >= pttl {
			err = b.rdb.PExpireAt(ctx, k, time.UnixMilli(1)).Err()
		} else {
			err = b.rdb.PExpire(ctx, k, pttl-d).Err()
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Waiting is closed once a blocking read is parked on the server (the
// server's own blocked_clients, read until it is at least one): the suites
// order their appends with it. The key is not consulted.
func (b *ValkeyClockBridge) Waiting(domain.Key) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), valkeyGuard)
		defer cancel()
		for ctx.Err() == nil {
			if blockedClients(ctx, b.rdb) > 0 {
				close(ch)
				return
			}
		}
	}()
	return ch
}

// ReadersWaiting is closed once the server reports at least as many
// blocked clients as there are keys (its own blocked_clients, read until it
// is): every reader the suite started is parked on the server, each on a
// connection of its own. The keys are counted, not consulted. The read goes
// through the bridge's own client, which a store under test never shares,
// so asking does not take a connection of the pools being tested.
func (b *ValkeyClockBridge) ReadersWaiting(keys []domain.Key) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), valkeyGuard)
		defer cancel()
		for ctx.Err() == nil {
			if blockedClients(ctx, b.rdb) >= len(keys) {
				close(ch)
				return
			}
		}
	}()
	return ch
}

func blockedClients(ctx context.Context, rdb goredis.UniversalClient) int {
	var total atomic.Int64 // ForEachMaster runs its function on every node at once
	read := func(ctx context.Context, c *goredis.Client) error {
		info, err := c.Do(ctx, "INFO", "clients").Text()
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(info, "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "blocked_clients:"); ok {
				n, _ := strconv.Atoi(v)
				total.Add(int64(n))
			}
		}
		return nil
	}
	if cc, ok := rdb.(*goredis.ClusterClient); ok {
		_ = cc.ForEachMaster(ctx, read)
	} else if c, ok := rdb.(*goredis.Client); ok {
		_ = read(ctx, c)
	}
	return int(total.Load())
}

func (b *ValkeyClockBridge) AppendStream(ctx context.Context, k domain.Key, id *domain.StreamID, f map[string]string, o domain.AppendOpts, now time.Time) (domain.StreamID, error) {
	if err := b.sync(ctx, now); err != nil {
		return domain.StreamID{}, err
	}
	b.track(k)
	return b.EphemeralStore.AppendStream(ctx, k, id, f, o, now)
}
func (b *ValkeyClockBridge) ReadStreams(ctx context.Context, r []domain.StreamRead, l int, block bool, now time.Time) ([]domain.StreamBatch, error) {
	if err := b.sync(ctx, now); err != nil {
		return nil, err
	}
	return b.EphemeralStore.ReadStreams(ctx, r, l, block, now)
}
func (b *ValkeyClockBridge) StreamInfo(ctx context.Context, k domain.Key, now time.Time) (domain.StreamInfo, error) {
	if err := b.sync(ctx, now); err != nil {
		return domain.StreamInfo{}, err
	}
	return b.EphemeralStore.StreamInfo(ctx, k, now)
}
func (b *ValkeyClockBridge) StreamExpiry(ctx context.Context, k domain.Key, now time.Time) (time.Time, error) {
	if err := b.sync(ctx, now); err != nil {
		return time.Time{}, err
	}
	return b.EphemeralStore.StreamExpiry(ctx, k, now)
}
func (b *ValkeyClockBridge) HashSet(ctx context.Context, k domain.Key, f, v string, ttl time.Duration, now time.Time) error {
	if err := b.sync(ctx, now); err != nil {
		return err
	}
	b.track(k)
	return b.EphemeralStore.HashSet(ctx, k, f, v, ttl, now)
}
func (b *ValkeyClockBridge) HashGet(ctx context.Context, k domain.Key, f string, now time.Time) (string, bool, error) {
	if err := b.sync(ctx, now); err != nil {
		return "", false, err
	}
	return b.EphemeralStore.HashGet(ctx, k, f, now)
}
func (b *ValkeyClockBridge) HashGetAll(ctx context.Context, k domain.Key, now time.Time) (map[string]string, error) {
	if err := b.sync(ctx, now); err != nil {
		return nil, err
	}
	return b.EphemeralStore.HashGetAll(ctx, k, now)
}
func (b *ValkeyClockBridge) HashDel(ctx context.Context, k domain.Key, f string, now time.Time) error {
	if err := b.sync(ctx, now); err != nil {
		return err
	}
	return b.EphemeralStore.HashDel(ctx, k, f, now)
}
func (b *ValkeyClockBridge) Set(ctx context.Context, k domain.Key, v []byte, ttl time.Duration, now time.Time) error {
	if err := b.sync(ctx, now); err != nil {
		return err
	}
	b.track(k)
	return b.EphemeralStore.Set(ctx, k, v, ttl, now)
}
func (b *ValkeyClockBridge) Get(ctx context.Context, k domain.Key, now time.Time) ([]byte, bool, error) {
	if err := b.sync(ctx, now); err != nil {
		return nil, false, err
	}
	return b.EphemeralStore.Get(ctx, k, now)
}
