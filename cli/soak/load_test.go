package soak

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// Exact quantiles of the driver's own samples: nearest rank, in ms.
func TestDistIsNearestRank(t *testing.T) {
	xs := make([]float64, 0, 100)
	for i := 100; i >= 1; i-- {
		xs = append(xs, float64(i))
	}
	d := distOf(xs)
	assert.Equal(t, 100, d.N)
	assert.Equal(t, 50.0, d.P50)
	assert.Equal(t, 95.0, d.P95)
	assert.Equal(t, 99.0, d.P99)
	assert.Equal(t, 100.0, d.Max)
	assert.InDelta(t, 50.5, d.Mean, 1e-9)
	assert.Equal(t, Dist{}, distOf(nil), "nothing observed reads zero")
}

// The node's numbers are the difference of two readings of every node's
// GET /v1/admin/metrics: counters by name (and an attribute), histograms
// by their buckets, summed over nodes and series, their quantiles read
// from the buckets the run added.
func TestNodeCountsAreDeltasOfTheMetrics(t *testing.T) {
	bounds := []float64{0.001, 0.002, 0.005}
	before := []telemetry.Metric{
		{Name: telemetry.MetricRuntimeTurns, Attributes: map[string]string{"turn.exit": "final", "node.id": "a"}, Value: 10},
		{Name: telemetry.MetricMeterPrefix + domain.CounterSteps, Attributes: map[string]string{"node.id": "a"}, Value: 30},
		{Name: telemetry.MetricRuntimeStepTime, Attributes: map[string]string{"node.id": "a"}, Value: 0.05, Count: 30, Bounds: bounds, Buckets: []uint64{30, 0, 0, 0}},
	}
	after := []telemetry.Metric{
		{Name: telemetry.MetricRuntimeTurns, Attributes: map[string]string{"turn.exit": "final", "node.id": "a"}, Value: 20},
		{Name: telemetry.MetricRuntimeTurns, Attributes: map[string]string{"turn.exit": "crash", "node.id": "a"}, Value: 1},
		{Name: telemetry.MetricRuntimeTurns, Attributes: map[string]string{"turn.exit": "final", "node.id": "b"}, Value: 5},
		{Name: telemetry.MetricMeterPrefix + domain.CounterSteps, Attributes: map[string]string{"node.id": "a"}, Value: 60},
		{Name: telemetry.MetricMeterPrefix + domain.CounterSteps, Attributes: map[string]string{"node.id": "b"}, Value: 10},
		// node a added 20 steps in (1ms, 2ms]; node b 10 in (2ms, 5ms]
		{Name: telemetry.MetricRuntimeStepTime, Attributes: map[string]string{"node.id": "a"}, Value: 0.08, Count: 50, Bounds: bounds, Buckets: []uint64{30, 20, 0, 0}},
		{Name: telemetry.MetricRuntimeStepTime, Attributes: map[string]string{"node.id": "b"}, Value: 0.03, Count: 10, Bounds: bounds, Buckets: []uint64{0, 0, 10, 0}},
	}
	n := nodeDelta(before, after)
	assert.Equal(t, 16.0, n.Turns, "every exit, every node")
	assert.Equal(t, map[string]float64{"final": 15, "crash": 1}, n.TurnsByExit)
	assert.Equal(t, 40.0, n.Steps)
	assert.Equal(t, 30, n.StepMS.N)
	assert.InDelta(t, 2.0, n.StepMS.Mean, 1e-9, "the added sum over the added count: 60 ms over 30 steps")
	assert.InDelta(t, 1.75, n.StepMS.P50, 1e-9, "the 15th of 30 lies three quarters into (1ms, 2ms]")
	assert.Greater(t, n.StepMS.P95, 2.0, "the slowest third lie in (2ms, 5ms]")
	assert.LessOrEqual(t, n.StepMS.P99, 5.0)
	assert.Equal(t, Dist{}, n.CommitMS, "a histogram neither reading has reads zero")
}

// The delivery lag is each frame a follower received against its ledger
// row's time: the receive minus the commit, in ms; a frame the ledger does
// not hold is not counted.
func TestLagMatchesFramesToTheirRows(t *testing.T) {
	t0 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	frames := []followed{
		{session: "s1", pos: 4, at: t0.Add(3 * time.Millisecond)},
		{session: "s1", pos: 6, at: t0.Add(17 * time.Millisecond)},
		{session: "s2", pos: 4, at: t0.Add(5 * time.Millisecond)},
		{session: "s2", pos: 9, at: t0.Add(time.Second)}, // not in the ledger
	}
	rows := map[string]map[int64]time.Time{
		"s1": {4: t0, 6: t0.Add(7 * time.Millisecond)},
		"s2": {4: t0},
	}
	d, matched := lagOf(frames, rows)
	assert.Equal(t, 3, matched)
	assert.Equal(t, 3, d.N)
	assert.Equal(t, 10.0, d.Max)
	assert.Equal(t, 5.0, d.P50)
}

// loadNode is a node over the routes the load mode reads: sessions open
// with one root; a post answers with a reply on the root's stream at once
// (or never, for a text that says so); the metrics count a turn and two
// steps per reply; the ledger holds every row with its time.
type loadNode struct {
	mu       sync.Mutex
	name     string
	opened   []string
	rows     map[string][]map[string]any // per session
	subs     map[string][]chan string    // per session: SSE frames, preformatted
	replies  int
	t0       time.Time
	next     atomic.Int64
	settings bool // the app's settings pin a real model
}

func newLoadNode(name string) *loadNode {
	return &loadNode{name: name, rows: map[string][]map[string]any{}, subs: map[string][]chan string{}, t0: time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)}
}

func (n *loadNode) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/me", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"subject":"loader","scopes":["sessions:create"]}`))
	})
	mux.HandleFunc("GET /v1/admin/apps/{app}/settings", func(w http.ResponseWriter, r *http.Request) {
		if n.settings {
			_, _ = w.Write([]byte(`{"app":"care","models":{"default":{"model":"claude-x","api":"anthropic"}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found.settings","reason":"none"}`))
	})
	mux.HandleFunc("POST /v1/apps/{app}/ingress/latest/sessions", func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		sid := fmt.Sprintf("%s-s%d", n.name, len(n.opened)+1)
		n.opened = append(n.opened, sid)
		n.rows[sid] = nil
		n.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"session_id":%q}`, sid)
	})
	mux.HandleFunc("GET /v1/apps/{app}/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"session":{"id":%q,"entry_agent":"front","params":{"models":{"front":{"api":"scripted"}}}}}`, r.PathValue("id"))
	})
	mux.HandleFunc("POST /v1/apps/{app}/sessions/{id}/agents/{agent}/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Payload struct {
				Text string `json:"text"`
			} `json:"payload"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sid := r.PathValue("id")
		n.mu.Lock()
		seq := n.add(sid, map[string]any{"entry": "message", "kind": "user_msg", "to_agent": "front"})
		var frame string
		if !strings.Contains(body.Payload.Text, "never answer") {
			pos := n.add(sid, map[string]any{"entry": "outbox", "kind": "reply", "from_agent": "front", "payload": map[string]any{"text": "ok"}})
			n.replies++
			frame = fmt.Sprintf("event: reply\nid: %d-0\ndata: {\"text\":\"ok\"}\n\n", pos)
		}
		subs := append([]chan string(nil), n.subs[sid]...)
		n.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"message_id":"m","seq":%d}`, seq)
		if frame != "" {
			for _, c := range subs {
				c <- frame
			}
		}
	})
	mux.HandleFunc("GET /v1/apps/{app}/sessions/{id}/agents/{agent}/events", func(w http.ResponseWriter, r *http.Request) {
		sid := r.PathValue("id")
		c := make(chan string, 64)
		n.mu.Lock()
		n.subs[sid] = append(n.subs[sid], c)
		n.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case f := <-c:
				_, _ = w.Write([]byte(f))
				w.(http.Flusher).Flush()
			}
		}
	})
	mux.HandleFunc("GET /v1/apps/{app}/sessions/{id}/ledger", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		n.mu.Lock()
		var out []map[string]any
		for _, row := range n.rows[r.PathValue("id")] {
			if row["pos"].(int64) > after {
				out = append(out, row)
			}
		}
		n.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{"session": map[string]any{"id": r.PathValue("id"), "entry_agent": "front"}, "entries": out})
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("GET /v1/admin/metrics", func(w http.ResponseWriter, r *http.Request) {
		n.mu.Lock()
		k := uint64(n.replies)
		n.mu.Unlock()
		ms := []telemetry.Metric{
			{Name: telemetry.MetricRuntimeTurns, Attributes: map[string]string{"turn.exit": "final"}, Value: float64(k)},
			{Name: telemetry.MetricMeterPrefix + domain.CounterSteps, Attributes: map[string]string{}, Value: float64(2 * k)},
			{Name: telemetry.MetricRuntimeStepTime, Attributes: map[string]string{}, Value: 0.0015 * float64(2*k), Count: 2 * k,
				Bounds: []float64{0.001, 0.002}, Buckets: []uint64{0, 2 * k, 0}},
		}
		raw, _ := json.Marshal(map[string]any{"metrics": ms})
		_, _ = w.Write(raw)
	})
	return mux
}

// add appends a row to a session's ledger; the caller holds the lock.
func (n *loadNode) add(sid string, row map[string]any) int64 {
	pos := int64(len(n.rows[sid]) + 1)
	row["pos"] = pos
	row["at"] = n.t0.Format(time.RFC3339Nano)
	if row["entry"] == "message" {
		row["seq"] = pos
	}
	n.rows[sid] = append(n.rows[sid], row)
	return pos
}

func (n *loadNode) sessions() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.opened...)
}

// streamAPI is httpAPI that also follows an SSE route.
type streamAPI struct{ httpAPI }

func (a streamAPI) Stream(ctx context.Context, path string, opened func(), frame func(event, id, data string)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return domain.New("unavailable.stream", res.Status)
	}
	if opened != nil {
		opened()
	}
	return ReadSSE(ctx, res.Body, frame)
}

func loadOpts(t *testing.T, servers ...string) LoadOptions {
	return LoadOptions{
		Servers: servers, App: "care", Turns: []string{"hello", "and again"}, TurnsPerSession: 3,
		Sessions: 4, Followers: 2, OutDir: t.TempDir(), TurnTimeout: time.Minute,
		Label: "fake", Notes: []string{"store: a fake node written for this test"},
	}
}

// A load run against a node: every session opened, every turn posted and
// answered on the root's stream, the node's counters read before and after,
// the followers' frames matched to the ledger, the report written as
// markdown and JSON with the method beside the numbers.
func TestRunLoadDrivesSessionsAndReports(t *testing.T) {
	node := newLoadNode("a")
	srv := httptest.NewServer(node.handler())
	defer srv.Close()
	opts := loadOpts(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rep, err := RunLoad(ctx, []Streamer{streamAPI{httpAPI{srv.URL}}}, opts)
	require.NoError(t, err)

	assert.Equal(t, "loader", rep.Subject)
	assert.Equal(t, 4, rep.Opened)
	assert.Len(t, node.sessions(), 4)
	assert.Equal(t, 12, rep.Posts, "three turns a session")
	assert.Equal(t, 12, rep.Replies)
	assert.Zero(t, rep.Timeouts)
	assert.Equal(t, 12, rep.TurnMS.N)
	assert.Equal(t, 4, rep.OpenMS.N)
	assert.Equal(t, 12.0, rep.Drive.Node.Turns, "the node's own count of the turns the drive ran")
	assert.Equal(t, 24.0, rep.Drive.Node.Steps)
	assert.InDelta(t, 1.5, rep.Drive.Node.StepMS.P50, 1e-9, "from the step histogram's buckets")
	assert.Equal(t, 2, rep.Lag.Followers)
	assert.Equal(t, 6, rep.Lag.Frames, "two followers, each on a session of three replies")
	assert.Equal(t, 6, rep.Lag.Matched)
	assert.Empty(t, rep.Errors)

	md, err := os.ReadFile(filepath.Join(opts.OutDir, "load.md"))
	require.NoError(t, err)
	for _, want := range []string{"store: a fake node written for this test", "driver's clock", "GET /v1/admin/metrics", "steps/s", "p99"} {
		assert.Contains(t, string(md), want)
	}
	raw, err := os.ReadFile(filepath.Join(opts.OutDir, "load.json"))
	require.NoError(t, err)
	var back LoadReport
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, 12, back.Replies)
	assert.Contains(t, back.Method, "store: a fake node written for this test")
}

// Two nodes: the sessions alternate between them, and the node numbers
// are both nodes' together.
func TestRunLoadSplitsSessionsAcrossNodes(t *testing.T) {
	a, b := newLoadNode("a"), newLoadNode("b")
	sa, sb := httptest.NewServer(a.handler()), httptest.NewServer(b.handler())
	defer sa.Close()
	defer sb.Close()
	opts := loadOpts(t, sa.URL, sb.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rep, err := RunLoad(ctx, []Streamer{streamAPI{httpAPI{sa.URL}}, streamAPI{httpAPI{sb.URL}}}, opts)
	require.NoError(t, err)
	assert.Len(t, a.sessions(), 2)
	assert.Len(t, b.sessions(), 2)
	assert.Equal(t, 12, rep.Replies)
	assert.Equal(t, 12.0, rep.Drive.Node.Turns, "both nodes' turns")
	assert.Equal(t, []string{sa.URL, sb.URL}, rep.Servers)
}

// A turn that is never answered ends at the turn timeout (the driver's,
// handed in as After so the test waits on nothing), counted, and its
// session goes on.
func TestRunLoadCountsATimeout(t *testing.T) {
	node := newLoadNode("a")
	srv := httptest.NewServer(node.handler())
	defer srv.Close()
	opts := loadOpts(t, srv.URL)
	opts.Sessions, opts.Followers, opts.TurnsPerSession = 1, 0, 2
	opts.Turns = []string{"never answer this", "hello"}
	fired := make(chan time.Time)
	close(fired)
	var timers atomic.Int64
	opts.After = func(d time.Duration) <-chan time.Time {
		if d != opts.TurnTimeout {
			return fired // the metrics' waits: at once (the fake's counters agree at once)
		}
		if timers.Add(1) == 1 {
			return fired // the first turn's timeout: at once
		}
		return make(chan time.Time) // the second turn's: never
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rep, err := RunLoad(ctx, []Streamer{streamAPI{httpAPI{srv.URL}}}, opts)
	require.NoError(t, err)
	assert.Equal(t, 2, rep.Posts)
	assert.Equal(t, 1, rep.Timeouts)
}

// Without --live a node off loopback, or an app that pins a real model,
// is refused before any session opens.
func TestRunLoadKeepsTheLiveGuard(t *testing.T) {
	node := newLoadNode("a")
	srv := httptest.NewServer(node.handler())
	defer srv.Close()
	opts := loadOpts(t, "https://agents.example.com")
	_, err := RunLoad(context.Background(), []Streamer{streamAPI{httpAPI{srv.URL}}}, opts)
	assert.True(t, domain.HasCode(err, CodeLiveRequired), "%v", err)

	node.settings = true
	opts = loadOpts(t, srv.URL)
	_, err = RunLoad(context.Background(), []Streamer{streamAPI{httpAPI{srv.URL}}}, opts)
	assert.True(t, domain.HasCode(err, CodeLiveRequired), "%v", err)
	assert.Empty(t, node.sessions(), "nothing opened")

	_, err = RunLoad(context.Background(), []Streamer{streamAPI{httpAPI{srv.URL}}}, LoadOptions{Servers: []string{srv.URL}, App: "care"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "no turns: %v", err)
	_, err = RunLoad(context.Background(), nil, loadOpts(t))
	assert.True(t, domain.HasCode(err, "req.invalid"), "no node: %v", err)
}

// ReadSSE splits a stream into frames: event, id and data, a blank line
// ending each, comments skipped.
func TestReadSSE(t *testing.T) {
	var got []string
	err := ReadSSE(context.Background(), strings.NewReader(": ping\n\nevent: reply\nid: 7-0\ndata: {\"text\":\"a\"}\n\nevent: delta\ndata: x\n\n"), func(event, id, data string) {
		got = append(got, event+"|"+id+"|"+data)
	})
	require.NoError(t, err)
	assert.Equal(t, []string{`reply|7-0|{"text":"a"}`, "delta||x"}, got)
}

// The opens connect at most OpenConcurrency at a time: a burst of new
// connections past the listener's backlog is reset (macOS's is 128). The
// fake holds each open until four are in flight, so a fifth in flight at
// once is seen.
func TestRunLoadBoundsTheOpensInFlight(t *testing.T) {
	node := newLoadNode("a")
	var mu sync.Mutex
	cond := sync.NewCond(&mu)
	inflight, most := 0, 0
	inner := node.handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions") {
			mu.Lock()
			inflight++
			most = max(most, inflight)
			cond.Broadcast()
			for most < 4 {
				cond.Wait()
			}
			mu.Unlock()
			inner.ServeHTTP(w, r)
			mu.Lock()
			inflight--
			mu.Unlock()
			return
		}
		inner.ServeHTTP(w, r)
	}))
	defer srv.Close()
	opts := loadOpts(t, srv.URL)
	opts.Sessions, opts.OpenConcurrency, opts.TurnsPerSession, opts.Followers = 20, 4, 1, 0
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rep, err := RunLoad(ctx, []Streamer{streamAPI{httpAPI{srv.URL}}}, opts)
	require.NoError(t, err)
	assert.Equal(t, 20, rep.Opened)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 4, most, "four in flight, never more")
}
