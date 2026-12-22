package soak

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The load mode (`arbor soak --load`, docs/soak.md "Load"): many sessions
// at once against one node or several, each through a fixed number of
// turns, measured for throughput and latency rather than analyzed turn by
// turn. The driver's clock times what a client sees (an open, a post, a
// post to its reply on the root's stream); the nodes' own meter times what
// they did (turns, steps, commits and their latency, from GET
// /v1/admin/metrics read before and after); passive followers on the roots'
// streams time the delivery from the commit to the client.

// Streamer is an API that also follows an SSE route: opened is called once
// the response's headers are in (the tail is live), frame once per event,
// until ctx ends or the stream does.
type Streamer interface {
	API
	Stream(ctx context.Context, path string, opened func(), frame func(event, id, data string)) error
}

// LoadOptions is one load run.
type LoadOptions struct {
	// Servers are the nodes' base URLs, one per API RunLoad is handed, in
	// the same order: the loopback guard and the report read them.
	Servers []string
	App     string
	Root    string   // the root the sessions talk to ("" the first the app exposes)
	Turns   []string // the user messages, cycled
	// TurnsPerSession is how many turns each session is driven through
	// (0 = len(Turns)).
	TurnsPerSession int
	Sessions        int // sessions opened and driven at once (default 1)
	// OpenConcurrency bounds the opens and the tails' connects in flight
	// at once (default 64): a burst of new connections past the
	// listener's backlog (128 on macOS, kern.ipc.somaxconn) is reset.
	OpenConcurrency int
	// Followers are passive SSE tails on the sessions' roots, one per
	// session in order (wrapping), beside each driver's own tail.
	Followers   int
	Params      json.RawMessage
	Live        bool
	OutDir      string        // where load.md and load.json go
	TurnTimeout time.Duration // how long one turn may take to reply (default 2m)
	Label       string        // the run's name in the report
	Notes       []string      // the method as the caller knows it: what ran where, what was mocked
	Now         func() time.Time
	// After is the driver's timer (the turn timeout, the settle deadline);
	// time.After when nil.
	After func(time.Duration) <-chan time.Time
	Log   io.Writer
}

func (o *LoadOptions) defaults() {
	if o.Sessions <= 0 {
		o.Sessions = 1
	}
	if o.OpenConcurrency <= 0 {
		o.OpenConcurrency = 64
	}
	if o.TurnsPerSession <= 0 {
		o.TurnsPerSession = len(o.Turns)
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = 2 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.After == nil {
		o.After = time.After
	}
	if o.Log == nil {
		o.Log = io.Discard
	}
}

// Dist is a distribution in milliseconds: exact from the driver's samples
// (nearest rank), estimated from a histogram's buckets for the node's
// (linear inside the bucket the rank falls in), with N the observations.
type Dist struct {
	N    int     `json:"n"`
	Mean float64 `json:"mean_ms"`
	P50  float64 `json:"p50_ms"`
	P95  float64 `json:"p95_ms"`
	P99  float64 `json:"p99_ms"`
	Max  float64 `json:"max_ms,omitempty"` // the driver's samples only
}

// NodeCounts is what the nodes' metrics added over a phase, summed over
// nodes and series.
type NodeCounts struct {
	Turns       float64            `json:"turns"`
	TurnsByExit map[string]float64 `json:"turns_by_exit,omitempty"`
	Steps       float64            `json:"steps"`   // arbor.meter.steps
	Commits     float64            `json:"commits"` // the commit histogram's count
	Claims      float64            `json:"claims"`
	StepMS      Dist               `json:"step_ms"`   // arbor.runtime.step.duration_seconds
	CommitMS    Dist               `json:"commit_ms"` // arbor.runtime.commit.duration_seconds
	TurnMS      Dist               `json:"turn_ms"`   // arbor.runtime.turn.duration_seconds (coarse buckets: its mean is the number to read)
	LLMMS       Dist               `json:"llm_ms"`    // arbor.llm.latency_seconds
}

// Phase is one phase of the run: its wall time on the driver's clock and
// what the nodes counted in it, with the rates.
type Phase struct {
	Seconds       float64    `json:"seconds"`
	Node          NodeCounts `json:"node"`
	TurnsPerSec   float64    `json:"turns_per_sec"`
	StepsPerSec   float64    `json:"steps_per_sec"`
	CommitsPerSec float64    `json:"commits_per_sec"`
}

// Lag is the followers' account: frames received, matched to their ledger
// rows, and the receive minus the row's time.
type Lag struct {
	Followers int  `json:"followers"`
	Frames    int  `json:"frames"`
	Late      int  `json:"late,omitempty"` // followers still short of their session's replies when the tails stopped
	Matched   int  `json:"matched"`
	MS        Dist `json:"ms"`
}

// LoadReport is one load run's numbers and its method.
type LoadReport struct {
	Label           string    `json:"label"`
	App             string    `json:"app"`
	Subject         string    `json:"subject"`
	Servers         []string  `json:"servers"`
	Sessions        int       `json:"sessions"`
	TurnsPerSession int       `json:"turns_per_session"`
	Followers       int       `json:"followers"`
	StartedAt       time.Time `json:"started_at"`
	Method          []string  `json:"method"`

	Opened      int     `json:"opened"`
	OpenSeconds float64 `json:"open_seconds"` // the opens' wall time; Open.Seconds runs on until the boot turns are done
	OpensPerSec float64 `json:"opens_per_sec"`
	OpenMS      Dist    `json:"open_ms"` // POST …/sessions, round trip
	Open        Phase   `json:"open"`

	Posts         int     `json:"posts"`
	PostsPerSec   float64 `json:"posts_per_sec"`
	PostMS        Dist    `json:"post_ms"` // POST …/messages, round trip
	Replies       int     `json:"replies"`
	Timeouts      int     `json:"timeouts"`
	RepliesPerSec float64 `json:"replies_per_sec"`
	TurnMS        Dist    `json:"turn_ms"` // the post sent to its reply frame received
	Drive         Phase   `json:"drive"`

	Lag    Lag      `json:"lag"`
	Errors []string `json:"errors,omitempty"`
}

// metricsSettle bounds the wait after the drive for the nodes' turn
// counters to reach the replies the driver saw (a turn is counted just
// after the commit its reply rides on).
const metricsSettle = 10 * time.Second

// RunLoad drives the load: the guard, the nodes' metrics read, every
// session opened at once, the drivers' tails and the followers attached,
// every session's turns driven (sessions in parallel, each turn after the
// last one's reply), the metrics read again, the followers' frames matched
// to their ledgers, and load.md and load.json written under OutDir.
// Sessions go to the APIs in turn (session i to apis[i % len(apis)]).
func RunLoad(ctx context.Context, apis []Streamer, opts LoadOptions) (*LoadReport, error) {
	opts.defaults()
	if len(apis) == 0 || len(apis) != len(opts.Servers) {
		return nil, domain.Invalid("a load needs a node", domain.FieldDetail("server", "required", "one server per node driven"))
	}
	if opts.App == "" {
		return nil, domain.Invalid("app is required", domain.FieldDetail("app", "required", "--app names the app to load"))
	}
	if len(opts.Turns) == 0 {
		return nil, domain.Invalid("no turns to send", domain.FieldDetail("turns", "empty", "the turns file has no messages"))
	}
	if !opts.Live {
		for _, s := range opts.Servers {
			if !IsLoopback(s) {
				return nil, liveRequired(fmt.Sprintf("%s is not on loopback, so its model cannot be assumed free", s))
			}
		}
	}
	var me struct {
		Subject string `json:"subject"`
	}
	if err := apis[0].Do(ctx, "GET", "/v1/me", nil, &me); err != nil {
		return nil, fmt.Errorf("who am I: %w", err)
	}
	if !opts.Live {
		raw, err := apis[0].Get(ctx, "/v1/admin/apps/"+url.PathEscape(opts.App)+"/settings")
		if err != nil && !domain.HasCode(err, "not_found") {
			return nil, fmt.Errorf("read the app's settings: %w", err)
		}
		if eps := realEndpoints(raw, true); len(eps) > 0 {
			return nil, liveRequired(fmt.Sprintf("app %s's settings pin a real model (%s)", opts.App, strings.Join(eps, ", ")))
		}
	}
	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return nil, domain.Invalid("cannot create the output directory", domain.FieldDetail("out", "io", err.Error()))
	}

	rep := &LoadReport{Label: opts.Label, App: opts.App, Subject: me.Subject, Servers: opts.Servers, Sessions: opts.Sessions,
		TurnsPerSession: opts.TurnsPerSession, Followers: opts.Followers, StartedAt: opts.Now().UTC()}
	rep.Method = append(loadMethod(opts, len(apis)), opts.Notes...)
	var errMu sync.Mutex
	fail := func(format string, args ...any) {
		errMu.Lock()
		defer errMu.Unlock()
		if len(rep.Errors) < 50 {
			rep.Errors = append(rep.Errors, fmt.Sprintf(format, args...))
		}
	}

	m0, err := readMetrics(ctx, apis)
	if err != nil {
		return nil, err
	}

	// open: every session at once, at most OpenConcurrency connecting at a
	// time
	dials := make(chan struct{}, opts.OpenConcurrency)
	sessions := make([]*loadSession, opts.Sessions)
	openMS := make([]float64, opts.Sessions)
	began := opts.Now()
	var wg sync.WaitGroup
	for i := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dials <- struct{}{}
			s, took, err := openLoadSession(ctx, apis[i%len(apis)], &opts)
			<-dials
			if err != nil {
				fail("open session %d: %v", i+1, err)
				openMS[i] = math.NaN()
				return
			}
			sessions[i], openMS[i] = s, took
		}()
	}
	wg.Wait()
	openSecs := opts.Now().Sub(began).Seconds()
	var opened []*loadSession
	var openSamples []float64
	for i, s := range sessions {
		if s != nil {
			opened = append(opened, s)
			openSamples = append(openSamples, openMS[i])
		}
	}
	rep.Opened, rep.OpenMS, rep.OpenSeconds = len(opened), distOf(openSamples), openSecs
	rep.OpensPerSec = rate(float64(rep.Opened), openSecs)
	// the sessions' boot turns run after their opens return: the open phase
	// ends once the nodes' counters stop moving
	m1, err := quiesce(ctx, apis, &opts)
	if err != nil {
		return nil, err
	}
	rep.Open.Seconds = opts.Now().Sub(began).Seconds()
	rep.Open.Node = nodeDelta(m0, m1)
	rep.Open.rates()
	fmt.Fprintf(opts.Log, "opened %d sessions in %.2fs\n", rep.Opened, rep.Open.Seconds)
	if ctx.Err() != nil || len(opened) == 0 {
		return rep, writeLoad(rep, opts)
	}

	// the tails: each driver's own, then the followers'
	tails, stopTails := context.WithCancel(ctx)
	defer stopTails()
	var tailsWG sync.WaitGroup
	var ready sync.WaitGroup
	for _, s := range opened {
		s.frames = make(chan frameAt, 64)
		ready.Add(1)
		tailsWG.Add(1)
		go func() {
			defer tailsWG.Done()
			dials <- struct{}{}
			once := sync.OnceFunc(func() { <-dials; ready.Done() })
			defer once()
			err := s.api.Stream(tails, s.tailPath(), once, func(event, id, _ string) {
				if event != "reply" {
					return
				}
				select {
				case s.frames <- frameAt{pos: streamPos(id), at: opts.Now()}:
				case <-tails.Done():
				}
			})
			if err != nil && tails.Err() == nil {
				fail("session %s: the driver's tail: %v", s.sid, err)
			}
		}()
	}
	fol := &followers{}
	for i := 0; i < opts.Followers; i++ {
		s := opened[i%len(opened)]
		ready.Add(1)
		tailsWG.Add(1)
		go func() {
			defer tailsWG.Done()
			dials <- struct{}{}
			once := sync.OnceFunc(func() { <-dials; ready.Done() })
			defer once()
			err := s.api.Stream(tails, s.tailPath(), once, func(_, id, _ string) {
				if pos := streamPos(id); pos > 0 {
					fol.add(followed{follower: i, session: s.sid, pos: pos, at: opts.Now()})
				}
			})
			if err != nil && tails.Err() == nil {
				fail("session %s: follower %d: %v", s.sid, i+1, err)
			}
		}()
	}
	ready.Wait()

	// drive: every session through its turns, in parallel
	began = opts.Now()
	for _, s := range opened {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.drive(ctx, &opts, fail)
		}()
	}
	wg.Wait()
	rep.Drive.Seconds = opts.Now().Sub(began).Seconds()
	var postMS, turnMS []float64
	for _, s := range opened {
		rep.Posts += s.posts
		rep.Replies += s.replies
		rep.Timeouts += s.timeouts
		postMS = append(postMS, s.postMS...)
		turnMS = append(turnMS, s.turnMS...)
	}
	rep.PostMS, rep.TurnMS = distOf(postMS), distOf(turnMS)
	rep.PostsPerSec = rate(float64(rep.Posts), rep.Drive.Seconds)
	rep.RepliesPerSec = rate(float64(rep.Replies), rep.Drive.Seconds)
	m2 := settle(ctx, apis, m1, float64(rep.Replies), &opts)
	rep.Drive.Node = nodeDelta(m1, m2)
	rep.Drive.rates()
	// A follower's frames arrive on its own stream, apart from the driver's,
	// so the last reply the driver saw may not have reached the follower
	// yet when the drive ends: each follower is drained to its session's
	// reply count before the tails stop, bounded by the turn timeout (a
	// follower still short then is reported late, never cut silently).
	rep.Lag.Late = fol.drain(ctx, opts.After(opts.TurnTimeout), func(i int) int {
		if len(opened) == 0 {
			return 0
		}
		return opened[i%len(opened)].replies
	}, opts.Followers)
	stopTails()
	tailsWG.Wait()
	fmt.Fprintf(opts.Log, "drove %d turns in %.2fs\n", rep.Replies, rep.Drive.Seconds)

	// the followers' delivery lag, against the ledger rows' times
	sctx := context.WithoutCancel(ctx)
	rows := map[string]map[int64]time.Time{}
	for i := 0; i < opts.Followers && i < len(opened); i++ {
		s := opened[i]
		led, err := fetchLedger(sctx, s.api, s.app, s.sid)
		if err != nil {
			fail("session %s: read the ledger: %v", s.sid, err)
			continue
		}
		at := map[int64]time.Time{}
		for _, e := range led.Rows {
			at[e.Pos] = e.At
		}
		rows[s.sid] = at
	}
	frames := fol.all()
	rep.Lag.Followers, rep.Lag.Frames = opts.Followers, len(frames)
	rep.Lag.MS, rep.Lag.Matched = lagOf(frames, rows)
	return rep, writeLoad(rep, opts)
}

// loadMethod is what the engine itself knows of the method.
func loadMethod(opts LoadOptions, nodes int) []string {
	return []string{
		fmt.Sprintf("driver: %d sessions opened at once through the ingress latest (at most %d connecting at a time, the tails' connects too: a burst past the listener's backlog is reset), spread over %d node(s) in turn; each driven through %d turns, a turn posted only after the last one's reply; all sessions in parallel", opts.Sessions, opts.OpenConcurrency, nodes, opts.TurnsPerSession),
		"driver's clock: an open is POST /v1/apps/{app}/ingress/latest/sessions round trip; a post is POST …/agents/{entry}/messages round trip; a turn is the post sent to its reply frame received on the driver's own SSE tail of the root (GET …/agents/{entry}/events, opened before the first post); exact nearest-rank quantiles",
		"node numbers: GET /v1/admin/metrics on every node before and after each phase, summed over nodes: turns (arbor.runtime.turns), steps (arbor.meter.steps), commits (the count of arbor.runtime.commit.duration_seconds); step and commit latency from the histograms' buckets the phase added, interpolated within a bucket (step bounds 0.5, 1, 2, 5, 10, 25, 50, 100 ms …; commit bounds 0.1, 0.25, 0.5, 1, 2, 5, 10, 25 ms …), so a quantile is good to its bucket",
		fmt.Sprintf("followers: %d passive SSE tails on the roots of the first sessions (one each, wrapping), attached before the drive; lag is a frame's receive time on the driver's clock minus its ledger row's time on the node's clock, which is the instant its commit began, so the lag holds the commit, the pump to the stream and the SSE write (the same clock when the node runs in the driver's process; across machines it includes their skew)", opts.Followers),
		"rates: a phase's count over its wall time on the driver's clock; opens/s is the sessions over the opens' own wall time, and the open phase runs on until the nodes' turn and step counters stop moving (three readings 50 ms apart agree), so its node numbers are the sessions' boot turns",
	}
}

func rate(n, secs float64) float64 {
	if secs <= 0 {
		return 0
	}
	return n / secs
}

func (p *Phase) rates() {
	p.TurnsPerSec = rate(p.Node.Turns, p.Seconds)
	p.StepsPerSec = rate(p.Node.Steps, p.Seconds)
	p.CommitsPerSec = rate(p.Node.Commits, p.Seconds)
}

// loadSession is one session the load drives.
type loadSession struct {
	api      Streamer
	app, sid string
	entry    string
	frames   chan frameAt

	posts, replies, timeouts int
	postMS, turnMS           []float64
}

type frameAt struct {
	pos int64
	at  time.Time
}

func (s *loadSession) tailPath() string {
	return sessionPath(s.app, s.sid, "/agents/"+url.PathEscape(s.entry)+"/events")
}

// openLoadSession opens one session, timing the open, and reads its entry
// agent; without --live a session whose pinned model config is a real
// provider is terminated and refused.
func openLoadSession(ctx context.Context, api Streamer, opts *LoadOptions) (*loadSession, float64, error) {
	body := map[string]any{}
	if len(opts.Params) > 0 {
		body["params"] = opts.Params
	}
	if opts.Root != "" {
		body["root"] = opts.Root
	}
	var created struct {
		SessionID string `json:"session_id"`
	}
	began := opts.Now()
	if err := api.Do(ctx, "POST", "/v1/apps/"+url.PathEscape(opts.App)+"/ingress/latest/sessions", body, &created); err != nil {
		return nil, 0, fmt.Errorf("create a session: %w", err)
	}
	took := ms(opts.Now().Sub(began))
	var got struct {
		Session struct {
			EntryAgent string          `json:"entry_agent"`
			Params     json.RawMessage `json:"params"`
		} `json:"session"`
	}
	if err := api.Do(ctx, "GET", sessionPath(opts.App, created.SessionID, ""), nil, &got); err != nil {
		return nil, 0, fmt.Errorf("read session %s: %w", created.SessionID, err)
	}
	if !opts.Live {
		if eps := realEndpoints(got.Session.Params, false); len(eps) > 0 {
			_ = api.Do(ctx, "DELETE", sessionPath(opts.App, created.SessionID, ""), nil, nil)
			return nil, 0, liveRequired(fmt.Sprintf("the node runs app %s on a real model (%s); session %s was terminated before any message", opts.App, strings.Join(eps, ", "), created.SessionID))
		}
	}
	if got.Session.EntryAgent == "" {
		return nil, 0, domain.Invalid(fmt.Sprintf("session %s has no entry agent to talk to", created.SessionID))
	}
	return &loadSession{api: api, app: opts.App, sid: created.SessionID, entry: got.Session.EntryAgent}, took, nil
}

// drive posts each turn and waits for its reply frame (a reply whose
// position is past the post's), the turn timeout, or ctx. A failed post
// stops the session.
func (s *loadSession) drive(ctx context.Context, opts *LoadOptions, fail func(string, ...any)) {
	path := sessionPath(s.app, s.sid, "/agents/"+url.PathEscape(s.entry)+"/messages")
	for i := 0; i < opts.TurnsPerSession; i++ {
		if ctx.Err() != nil {
			return
		}
		text := opts.Turns[i%len(opts.Turns)]
		var posted struct {
			Seq int64 `json:"seq"`
		}
		sent := opts.Now()
		if err := s.api.Do(ctx, "POST", path, map[string]any{"payload": map[string]string{"text": text}}, &posted); err != nil {
			if ctx.Err() == nil {
				fail("session %s turn %d: post: %v", s.sid, i+1, err)
			}
			return
		}
		s.posts++
		s.postMS = append(s.postMS, ms(opts.Now().Sub(sent)))
		timeout := opts.After(opts.TurnTimeout)
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-timeout:
				s.timeouts++
				break wait
			case f := <-s.frames:
				if f.pos <= posted.Seq {
					continue // an earlier turn's reply, replayed
				}
				s.replies++
				s.turnMS = append(s.turnMS, ms(f.at.Sub(sent)))
				break wait
			}
		}
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// streamPos is a stream id's position ("{pos}-0", the ledger position of
// the outbox row it carries); 0 when it is not one.
func streamPos(id string) int64 {
	major, _, _ := strings.Cut(id, "-")
	n, err := strconv.ParseInt(major, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// followed is one frame a follower received.
type followed struct {
	follower int
	session  string
	pos      int64
	at       time.Time
}

type followers struct {
	mu      sync.Mutex
	frames  []followed
	changed chan struct{} // closed and replaced on every add (drain waits on it)
}

func (f *followers) add(x followed) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frames = append(f.frames, x)
	if f.changed != nil {
		close(f.changed)
		f.changed = nil
	}
}

// drain waits until every follower i of n has received at least want(i)
// frames, or the deadline passes, or ctx ends; it returns how many
// followers were still short.
func (f *followers) drain(ctx context.Context, deadline <-chan time.Time, want func(i int) int, n int) int {
	for {
		f.mu.Lock()
		counts := make([]int, n)
		for _, x := range f.frames {
			if x.follower < n {
				counts[x.follower]++
			}
		}
		short := 0
		for i := 0; i < n; i++ {
			if counts[i] < want(i) {
				short++
			}
		}
		if short == 0 {
			f.mu.Unlock()
			return 0
		}
		if f.changed == nil {
			f.changed = make(chan struct{})
		}
		ch := f.changed
		f.mu.Unlock()
		select {
		case <-ch:
		case <-deadline:
			return short
		case <-ctx.Done():
			return short
		}
	}
}

func (f *followers) all() []followed {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]followed(nil), f.frames...)
}

// lagOf is the delivery lag of each frame whose ledger row is known: its
// receive minus the row's time, in ms; matched is how many were.
func lagOf(frames []followed, rows map[string]map[int64]time.Time) (Dist, int) {
	var xs []float64
	for _, f := range frames {
		at, ok := rows[f.session][f.pos]
		if !ok || at.IsZero() {
			continue
		}
		xs = append(xs, ms(f.at.Sub(at)))
	}
	return distOf(xs), len(xs)
}

// distOf is the exact distribution of xs (ms): nearest-rank quantiles.
func distOf(xs []float64) Dist {
	if len(xs) == 0 {
		return Dist{}
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	var sum float64
	for _, x := range s {
		sum += x
	}
	rank := func(q float64) float64 {
		i := int(math.Ceil(q*float64(len(s)))) - 1
		return s[max(min(i, len(s)-1), 0)]
	}
	return Dist{N: len(s), Mean: sum / float64(len(s)), P50: rank(0.5), P95: rank(0.95), P99: rank(0.99), Max: s[len(s)-1]}
}

// readMetrics reads every node's GET /v1/admin/metrics, each series named
// by its node's index so two nodes' series never merge before the delta.
func readMetrics(ctx context.Context, apis []Streamer) ([]telemetry.Metric, error) {
	var all []telemetry.Metric
	for i, api := range apis {
		var got struct {
			Metrics []telemetry.Metric `json:"metrics"`
		}
		if err := api.Do(ctx, "GET", "/v1/admin/metrics", nil, &got); err != nil {
			return nil, fmt.Errorf("read node %d's metrics: %w", i+1, err)
		}
		for _, m := range got.Metrics {
			attrs := map[string]string{"load.node": strconv.Itoa(i)}
			for k, v := range m.Attributes {
				attrs[k] = v
			}
			m.Attributes = attrs
			all = append(all, m)
		}
	}
	return all, nil
}

// quietReads is how many readings in a row, quietGap apart, must agree on
// the nodes' turns and steps for quiesce to call them quiet.
const (
	quietReads = 3
	quietGap   = 50 * time.Millisecond
)

// quiesce reads the metrics until the nodes' turn and step counters stop
// moving (quietReads readings quietGap apart agree) or metricsSettle
// passes, and returns the last reading.
func quiesce(ctx context.Context, apis []Streamer, opts *LoadOptions) ([]telemetry.Metric, error) {
	deadline := opts.After(metricsSettle)
	var last []telemetry.Metric
	same := 0
	for {
		m, err := readMetrics(ctx, apis)
		if err != nil {
			return nil, err
		}
		if last != nil {
			if d := nodeDelta(last, m); d.Turns == 0 && d.Steps == 0 {
				same++
			} else {
				same = 0
			}
		}
		last = m
		if same >= quietReads-1 {
			return m, nil
		}
		select {
		case <-deadline:
			return m, nil
		case <-ctx.Done():
			return m, nil
		case <-opts.After(quietGap):
		}
	}
}

// settle reads the metrics until the nodes' turn counters since base reach
// want (the replies the driver saw) or metricsSettle passes, and returns
// the last reading.
func settle(ctx context.Context, apis []Streamer, base []telemetry.Metric, want float64, opts *LoadOptions) []telemetry.Metric {
	deadline := opts.After(metricsSettle)
	for {
		m, err := readMetrics(context.WithoutCancel(ctx), apis)
		if err != nil {
			return base
		}
		if nodeDelta(base, m).Turns >= want {
			return m
		}
		select {
		case <-deadline:
			return m
		case <-opts.After(20 * time.Millisecond):
		}
	}
}

func seriesKey(m telemetry.Metric) string {
	keys := make([]string, 0, len(m.Attributes))
	for k := range m.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(m.Name)
	for _, k := range keys {
		b.WriteString("|" + k + "=" + m.Attributes[k])
	}
	return b.String()
}

// nodeDelta is what after added to before, series by series.
func nodeDelta(before, after []telemetry.Metric) NodeCounts {
	prev := map[string]telemetry.Metric{}
	for _, m := range before {
		prev[seriesKey(m)] = m
	}
	var n NodeCounts
	hists := map[string]*telemetry.MetricSample{}
	addHist := func(name string, m, p telemetry.Metric) {
		h := hists[name]
		if h == nil {
			h = &telemetry.MetricSample{Name: name, Kind: telemetry.MetricHistogram, Bounds: append([]float64(nil), m.Bounds...), Buckets: make([]float64, len(m.Buckets))}
			hists[name] = h
		}
		h.Value += float64(m.Count) - float64(p.Count)
		h.Sum += m.Value - p.Value
		if len(m.Buckets) != len(h.Buckets) {
			return // bounds that differ: the count and sum still add
		}
		for i, c := range m.Buckets {
			var was uint64
			if i < len(p.Buckets) {
				was = p.Buckets[i]
			}
			h.Buckets[i] += float64(c) - float64(was)
		}
	}
	for _, m := range after {
		p := prev[seriesKey(m)]
		d := m.Value - p.Value
		switch m.Name {
		case telemetry.MetricRuntimeTurns:
			if d == 0 {
				continue
			}
			n.Turns += d
			if n.TurnsByExit == nil {
				n.TurnsByExit = map[string]float64{}
			}
			n.TurnsByExit[m.Attributes[string(telemetry.KeyTurnExit)]] += d
		case telemetry.MetricMeterPrefix + domain.CounterSteps:
			n.Steps += d
		case telemetry.MetricRuntimeClaims:
			n.Claims += d
		case telemetry.MetricRuntimeStepTime, telemetry.MetricRuntimeCommitTime, telemetry.MetricRuntimeTurnTime, telemetry.MetricLLMLatency:
			addHist(m.Name, m, p)
		}
	}
	dist := func(name string) Dist {
		h := hists[name]
		if h == nil || h.Value <= 0 {
			return Dist{}
		}
		d := Dist{N: int(h.Value), Mean: h.Sum / h.Value * 1000}
		if len(h.Buckets) > 0 {
			d.P50, d.P95, d.P99 = h.Quantile(0.5)*1000, h.Quantile(0.95)*1000, h.Quantile(0.99)*1000
		}
		return d
	}
	n.StepMS, n.CommitMS = dist(telemetry.MetricRuntimeStepTime), dist(telemetry.MetricRuntimeCommitTime)
	n.TurnMS, n.LLMMS = dist(telemetry.MetricRuntimeTurnTime), dist(telemetry.MetricLLMLatency)
	n.Commits = float64(n.CommitMS.N)
	return n
}

// ReadSSE reads an event stream from r, calling frame once per event (a
// blank line ends one; comments are skipped), until r ends or ctx does.
func ReadSSE(ctx context.Context, r io.Reader, frame func(event, id, data string)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	var event, id string
	var data []string
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		switch {
		case l == "":
			if event != "" || len(data) > 0 {
				frame(event, id, strings.Join(data, "\n"))
			}
			event, id, data = "", "", nil
		case strings.HasPrefix(l, ":"):
		case strings.HasPrefix(l, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(l, "event:"))
		case strings.HasPrefix(l, "id:"):
			id = strings.TrimSpace(strings.TrimPrefix(l, "id:"))
		case strings.HasPrefix(l, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(l, "data:"), " "))
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return domain.Unavailable("stream", err)
	}
	return nil
}
