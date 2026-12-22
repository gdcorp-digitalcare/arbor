package quality_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/check"
	evalmem "github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// T0 is the fake node's one instant.
var T0 = time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)

// fakeHost is a node of replays over the in-memory kernel store: each
// replay is a session with one root, front (the entry root); a turn of
// front is two steps, a call of lookup ({"order":"A1"}, its state set)
// then a reply that ships the order, or under an overlay whose prompt
// style is "brief" one step that answers "ok". An import or a fork starts
// with a message waiting (the prefix cut after a user's message); a fresh
// open with none. While hold is set a replay's turns wait for release.
type fakeHost struct {
	coord *memory.CoordinationStore

	mu       sync.Mutex
	n        int
	replays  map[string]*fakeReplay
	changed  chan struct{}
	hold     bool
	held     []string
	live     int
	maxLive  int
	started  chan string
	starts   []string // "<case>/<arm name>" in start order
	failing  map[string]error
	inputs   map[string]int // a fork's origin's later inputs, by origin
	archived []string
	purged   []string

	// appsGate, when set, holds Apps (the listing a booting module's
	// resume starts with) until it is closed
	appsGate chan struct{}

	// the judges' replays (judge_test.go): the app's roots, what a judge
	// answers to a message (the score call's arguments, "" for none),
	// the messages judges were posted, whether their turns are held, and
	// a failure of their opens
	roots      map[string][]string
	judge      func(root, text string) string
	judged     []judged
	holdJudges bool
	heldJudges map[string]judged
	failJudge  error

	// the simulated users' replays (simulate_test.go): what a user answers
	// to its n-th message (a reply, or the done call's arguments; neither
	// for nothing), the messages users were posted, whether their turns
	// are held, and what was posted to the cells' replays
	user      func(n int, text string) (reply, done string)
	users     []judged
	holdUsers bool
	heldUsers map[string]judged
	posts     []posted

	// vary changes a cell's replay's reply and its cost by its spec (a
	// repeat's seed): "" and 0 keep them
	vary func(spec quality.SessionSpec) (reply string, cost int64)

	// the sessions graded by an eval (grade_test.go), read as given
	ledgers map[string]quality.Reading

	// what a revision's own document puts over a replay of it (a revision
	// whose prompt style is brief behaves as an overlay saying so)
	revisionOverlay map[int]domain.Overlay

	// the live revisions (view_quality_test.go)
	liveRevs []quality.LiveRevision

	// what Resolve answers for an overlay (nil: nothing resolves)
	resolve func(domain.Overlay) (map[string]domain.PinnedPrompt, error)

	// the promotions asked of the node (promote_test.go), what the next
	// one answers, and the base diff it reports
	promotions []promotion
	promoteErr error
	baseDiff   []quality.BaseDiff
	// onPromote runs after a promote is recorded (a test's fault to arm)
	onPromote func()
}

// promotion is a promote asked of the host.
type promotion struct {
	app        string
	base       quality.Base
	overlay    domain.Overlay
	from, note string
	again      bool
}

// Resolve answers h.resolve's map for the arm's overlay, nil without
// one (nothing resolves).
func (h *fakeHost) Resolve(_ context.Context, _ string, _ quality.Base, overlay domain.Overlay) (map[string]domain.PinnedPrompt, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.resolve == nil {
		return nil, nil
	}
	return h.resolve(overlay)
}

// Revision answers the base's own revision, else 7: the fake's latest (and
// every label's).
func (h *fakeHost) Revision(_ context.Context, _ string, base quality.Base) (int, error) {
	if base.Label == "" && base.Revision > 0 {
		return base.Revision, nil
	}
	return 7, nil
}

// Newest is revision 8 (one past latest's 7: a revision not yet serving).
func (h *fakeHost) Newest(context.Context, string) (int, error) { return 8, nil }

// Live is the live revisions the test set (h.liveRevs).
func (h *fakeHost) Live(context.Context, string) ([]quality.LiveRevision, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.liveRevs, nil
}

// Promote stages nothing: it records the promote and answers a draft over
// revision 7, tested on 3, with h.baseDiff.
func (h *fakeHost) Promote(_ context.Context, app string, base quality.Base, overlay domain.Overlay, from, note string, again bool) (quality.PromoteResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.promoteErr != nil {
		return quality.PromoteResult{}, h.promoteErr
	}
	h.promotions = append(h.promotions, promotion{app: app, base: base, overlay: overlay, from: from, note: note, again: again})
	if h.onPromote != nil {
		h.onPromote()
	}
	return quality.PromoteResult{Draft: json.RawMessage(`{"base_revision":7}`), BaseDiff: h.baseDiff, Tested: 3, Latest: 7}, nil
}

// posted is an item posted to a cell's replay.
type posted struct {
	session, participant, text string
}

// judged is a message posted to a judge's replay.
type judged struct {
	session, root, text string
}

type fakeReplay struct {
	spec   quality.SessionSpec
	closed bool
	gone   bool
	fed    int
}

func newFakeHost() *fakeHost {
	return &fakeHost{coord: memory.NewCoordinationStore(), replays: map[string]*fakeReplay{}, changed: make(chan struct{}),
		started: make(chan string, 100), failing: map[string]error{}, inputs: map[string]int{},
		roots: map[string][]string{"shop": {"front", "grader"}, quality.QualityApp: {quality.Grader, quality.UserRoot}},
		// the live session probes fork, of revision 5
		ledgers: map[string]quality.Reading{"s1": {Snapshot: domain.SessionSnapshot{Session: domain.Session{ID: "s1", Definition: domain.Definition{App: "shop", Revision: 5},
			Status: domain.SessionRunning}}}},
		judge:      func(string, string) string { return `{"score":4,"reason":"fine"}` },
		heldJudges: map[string]judged{}, heldUsers: map[string]judged{},
		user: func(int, string) (string, string) { return "", `{"outcome":"met","reason":"answered"}` }}
}

func (h *fakeHost) Roots(_ context.Context, app string) ([]string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	roots, ok := h.roots[app]
	if !ok {
		return nil, domain.NotFound("app", app)
	}
	return roots, nil
}

// isJudge says the spec is a judge's replay.
func isJudge(spec quality.SessionSpec) bool { return spec.Labels["quality.role"] == "judge" }

// isUser says the spec is a simulated user's replay.
func isUser(spec quality.SessionSpec) bool { return spec.Labels["quality.role"] == "user" }

func (h *fakeHost) broadcast() {
	close(h.changed)
	h.changed = make(chan struct{})
}

func (h *fakeHost) Apps(ctx context.Context) ([]string, error) {
	if h.appsGate != nil {
		select {
		case <-h.appsGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return []string{"shop"}, nil
}

func (h *fakeHost) start(spec quality.SessionSpec, waiting bool) (quality.Started, error) {
	ctx := context.Background()
	h.mu.Lock()
	defer h.mu.Unlock()
	if isJudge(spec) || isUser(spec) {
		return h.startJudgeLocked(spec)
	}
	if err := h.failing[spec.Labels["quality.arm"]]; err != nil {
		return quality.Started{}, err
	}
	h.n++
	id := fmt.Sprintf("t%02d", h.n)
	ses := domain.Session{ID: id, Definition: domain.Definition{App: spec.App, Release: "1.0.0", Revision: 1,
		Manifest: json.RawMessage(`{"app":"shop","roots":["front"], "session": {"exposed": ["front"]},"agents":{"front":{"modules":{}}}}`)}, Status: domain.SessionRunning,
		Kind: domain.SessionReplay, EntryAgent: id + "-front", CreatedAt: T0, Labels: spec.Labels}
	if spec.Until.Set() {
		ses.Caps = []domain.Cap{spec.Until.Cap(0)}
	}
	root := domain.Agent{ID: id + "-front", SessionID: id, DefinitionURN: "shop:front:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0}
	if err := h.coord.CreateSession(ctx, ses, []domain.Agent{root}, nil, nil); err != nil {
		return quality.Started{}, err
	}
	h.replays[id] = &fakeReplay{spec: spec}
	if waiting {
		h.insert(id, "where is my order?")
	}
	l, err := h.coord.LedgerSince(ctx, id, 0, 0)
	if err != nil {
		return quality.Started{}, err
	}
	var point int64 // a fresh open's is 0
	if waiting {
		point = l[len(l)-1].Pos
	}
	h.live++
	h.maxLive = max(h.maxLive, h.live)
	h.starts = append(h.starts, spec.Labels["quality.case"]+"/"+spec.Labels["quality.arm"])
	h.started <- id
	if waiting {
		h.turnLocked(id)
	}
	h.broadcast()
	return quality.Started{Session: id, Point: point}, nil
}

func (h *fakeHost) insert(id, text string) { h.insertTo(id, id+"-front", text) }

func (h *fakeHost) insertTo(id, agent, text string) {
	payload, _ := json.Marshal(map[string]string{"text": text})
	h.n++
	_, _, err := h.coord.InsertMessage(context.Background(), domain.Message{ID: fmt.Sprintf("m%03d", h.n), SessionID: id, ToAgent: agent, Kind: domain.KindUserMsg,
		Payload: payload, DeliverAt: T0, CreatedAt: T0}, T0)
	if err != nil {
		panic(err)
	}
}

// startJudgeLocked opens a judge's replay: a session of the judge's app
// with a root per root the app has, the first its entry.
func (h *fakeHost) startJudgeLocked(spec quality.SessionSpec) (quality.Started, error) {
	ctx := context.Background()
	if h.failJudge != nil {
		return quality.Started{}, h.failJudge
	}
	h.n++
	id := fmt.Sprintf("j%02d", h.n)
	roots := h.roots[spec.App]
	ses := domain.Session{ID: id, Definition: domain.Definition{App: spec.App, Release: "1.0.0", Revision: 1,
		Manifest: json.RawMessage(`{"app":"` + spec.App + `"}`)}, Status: domain.SessionRunning,
		Kind: domain.SessionReplay, EntryAgent: id + "-" + roots[0], CreatedAt: T0, Labels: spec.Labels}
	if spec.Until.Set() {
		ses.Caps = []domain.Cap{spec.Until.Cap(0)}
	}
	var agents []domain.Agent
	for _, r := range roots {
		agents = append(agents, domain.Agent{ID: id + "-" + r, SessionID: id, DefinitionURN: spec.App + ":" + r + ":1", Status: domain.AgentRunning,
			State: json.RawMessage(`{}`), MaxLifetimeAt: T0.Add(time.Hour), CreatedAt: T0})
	}
	if err := h.coord.CreateSession(ctx, ses, agents, nil, nil); err != nil {
		return quality.Started{}, err
	}
	h.replays[id] = &fakeReplay{spec: spec}
	h.live++
	h.started <- id
	h.broadcast()
	return quality.Started{Session: id}, nil
}

// judgeTurnLocked runs a judge's turn: the score call the judge answers
// (none for ""), then a sentence.
func (h *fakeHost) judgeTurnLocked(j judged) {
	ctx := context.Background()
	agent := j.session + "-" + j.root
	c, ok, err := h.coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	if err != nil || !ok {
		return
	}
	defer func() { _ = h.coord.ReleaseLease(ctx, agent, c.Agent.Epoch) }()
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	n := 1
	if args := h.judge(j.root, j.text); args != "" {
		quoted, _ := json.Marshal(args)
		call := domain.Step{Consumed: seqs, Recorded: json.RawMessage(`[{"type":"function_call","name":"score","arguments":` + string(quoted) + `,"call_id":"s1"}]`),
			Meter: domain.Meter{domain.CounterCostMicros: 10}}
		if err := h.coord.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: n, Node: "n", Out: call}, T0); err != nil {
			panic(err)
		}
		seqs, n = nil, n+1
	}
	say := domain.Step{Consumed: seqs, Recorded: json.RawMessage(`[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Judged."}]}]`),
		Done: true, Meter: domain.Meter{domain.CounterCostMicros: 20}}
	if err := h.coord.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: n, Node: "n", Out: say}, T0); err != nil {
		panic(err)
	}
}

// releaseJudges runs the judges' held turns.
func (h *fakeHost) releaseJudges() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.holdJudges = false
	for id, j := range h.heldJudges {
		delete(h.heldJudges, id)
		h.judgeTurnLocked(j)
	}
	h.broadcast()
}

func (h *fakeHost) setHoldJudges(on bool) {
	h.mu.Lock()
	h.holdJudges = on
	h.mu.Unlock()
}

// judgedMessages is the messages posted to judges, by session.
func (h *fakeHost) judgedMessages() map[string]judged {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]judged{}
	for _, j := range h.judged {
		out[j.session] = j
	}
	return out
}

// turnLocked runs front's turn now, or holds it.
func (h *fakeHost) turnLocked(id string) {
	if h.hold {
		h.held = append(h.held, id)
		return
	}
	ctx := context.Background()
	agent := id + "-front"
	c, ok, err := h.coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	if err != nil || !ok {
		return
	}
	defer func() { _ = h.coord.ReleaseLease(ctx, agent, c.Agent.Epoch) }()
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	t := h.replays[id]
	reply, cost := "Your order A1 ships Monday.", int64(50)
	if h.vary != nil {
		r, c := h.vary(t.spec)
		reply, cost = cmp.Or(r, reply), cmp.Or(c, cost)
	}
	n := 1
	style := t.spec.Overlay.PromptTexts()["style"]
	if o, ok := h.revisionOverlay[t.spec.Base.Revision]; ok && style == "" {
		style = o.PromptTexts()["style"]
	}
	if style != "brief" {
		state := json.RawMessage(`{"looked":true}`)
		call := domain.Step{Consumed: seqs, Recorded: json.RawMessage(`[{"type":"function_call","name":"lookup","arguments":"{\"order\":\"A1\"}","call_id":"c1"}]`),
			State: state, Notes: []domain.Note{domain.StateNote(state)}, Meter: domain.Meter{domain.CounterCostMicros: 100}}
		if err := h.coord.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: n, Node: "n", Out: call}, T0); err != nil {
			panic(err)
		}
		seqs, n = nil, n+1
		if a, _ := h.coord.GetAgent(ctx, agent); a.Status == domain.AgentParked {
			return
		}
	} else {
		reply = "ok"
	}
	items := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + reply + `"}]}]`
	say := domain.Step{Consumed: seqs, Recorded: json.RawMessage(items), Done: true, Meter: domain.Meter{domain.CounterCostMicros: cost},
		Send: []domain.Send{{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(`{"text":"` + reply + `"}`)}}}
	if err := h.coord.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: n, Node: "n", Out: say}, T0); err != nil {
		panic(err)
	}
}

// release runs the held turns.
func (h *fakeHost) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hold = false
	held := h.held
	h.held = nil
	for _, id := range held {
		h.turnLocked(id)
	}
	h.broadcast()
}

func (h *fakeHost) setHold(on bool) {
	h.mu.Lock()
	h.hold = on
	h.mu.Unlock()
}

func (h *fakeHost) Fork(_ context.Context, spec quality.SessionSpec) (quality.Started, error) {
	return h.start(spec, true)
}

func (h *fakeHost) Import(_ context.Context, spec quality.SessionSpec, file []byte) (quality.Started, error) {
	if len(file) == 0 {
		return quality.Started{}, domain.Invalid("no file")
	}
	return h.start(spec, true)
}

func (h *fakeHost) Open(_ context.Context, spec quality.SessionSpec) (quality.Started, error) {
	return h.start(spec, false)
}

func (h *fakeHost) replay(id string) (*fakeReplay, error) {
	t, ok := h.replays[id]
	if !ok || t.gone {
		return nil, domain.NotFound("session", id)
	}
	return t, nil
}

func (h *fakeHost) Feed(_ context.Context, session string) (quality.Fed, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.replay(session)
	if err != nil {
		return quality.Fed{}, err
	}
	if t.fed >= h.inputs[t.spec.Session] {
		return quality.Fed{Done: true}, nil
	}
	t.fed++
	h.insert(session, "and the other one?")
	h.turnLocked(session)
	h.broadcast()
	return quality.Fed{Posted: true}, nil
}

// Post posts an item; "bye" closes the replay after its turn.
func (h *fakeHost) Post(_ context.Context, session string, item quality.Given) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.replay(session)
	if err != nil {
		return err
	}
	var p struct{ Text string }
	_ = json.Unmarshal(item.Payload, &p)
	if isUser(t.spec) {
		j := judged{session: session, root: item.Root, text: p.Text}
		h.users = append(h.users, j)
		h.insertTo(session, session+"-"+item.Root, p.Text)
		if h.holdUsers {
			h.heldUsers[session] = j
		} else {
			h.userTurnLocked(j)
		}
		h.broadcast()
		return nil
	}
	if isJudge(t.spec) {
		root := item.Root
		if root == "" {
			root = h.roots[t.spec.App][0]
		}
		j := judged{session: session, root: root, text: p.Text}
		h.judged = append(h.judged, j)
		h.insertTo(session, session+"-"+root, p.Text)
		if h.holdJudges {
			h.heldJudges[session] = j
		} else {
			h.judgeTurnLocked(j)
		}
		h.broadcast()
		return nil
	}
	h.posts = append(h.posts, posted{session: session, participant: item.Participant, text: p.Text})
	h.insert(session, p.Text)
	h.turnLocked(session)
	if p.Text == "bye" {
		t.closed = true
		h.live--
	}
	h.broadcast()
	return nil
}

func (h *fakeHost) Terminate(_ context.Context, session string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, err := h.replay(session)
	if err != nil {
		return err
	}
	if !t.closed {
		t.closed = true
		h.live--
	}
	h.broadcast()
	return nil
}

func (h *fakeHost) Snapshot(ctx context.Context, session string) (quality.Reading, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.readLocked(ctx, session)
}

func (h *fakeHost) readLocked(ctx context.Context, session string) (quality.Reading, error) {
	if rd, ok := h.ledgers[session]; ok {
		return rd, nil
	}
	t, err := h.replay(session)
	if err != nil {
		return quality.Reading{}, err
	}
	snap, err := domain.SessionSnapshotOf(ctx, h.coord, domain.SnapshotQuery{SessionIDs: []string{session}, Ledger: true, Steps: true, Outside: true})
	if err != nil {
		return quality.Reading{}, err
	}
	if t.closed {
		snap.Session.Status = domain.SessionClosed
	}
	_, judging := h.heldJudges[session]
	_, using := h.heldUsers[session]
	rest := !slices.Contains(h.held, session) && !judging && !using
	consumed := map[int64]bool{}
	for _, e := range snap.Entries {
		if e.Entry == "processed" {
			consumed[e.Seq] = true
		}
	}
	for _, e := range snap.Entries {
		if e.Entry == "message" && !consumed[e.Seq] {
			rest = false
		}
	}
	return quality.Reading{Snapshot: snap, AtRest: rest}, nil
}

func (h *fakeHost) Wait(ctx context.Context, session string, done func(quality.Reading) bool) (quality.Reading, error) {
	for {
		h.mu.Lock()
		rd, err := h.readLocked(ctx, session)
		ch := h.changed
		h.mu.Unlock()
		if err != nil {
			return quality.Reading{}, err
		}
		if done(rd) {
			return rd, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return quality.Reading{}, ctx.Err()
		}
	}
}

// Compare: one row per step of each, differing when the replies differ.
func (h *fakeHost) Compare(ctx context.Context, baseline, replay quality.Started) (quality.Comparison, error) {
	a, err := h.Snapshot(ctx, baseline.Session)
	if err != nil {
		return quality.Comparison{}, err
	}
	b, err := h.Snapshot(ctx, replay.Session)
	if err != nil {
		return quality.Comparison{}, err
	}
	as, bs := check.SideOf(a.Snapshot, baseline.Point).Steps, check.SideOf(b.Snapshot, replay.Point).Steps
	c := quality.Comparison{Rows: max(len(as), len(bs)), FirstDifference: -1}
	for i := 0; i < c.Rows; i++ {
		if i >= len(as) || i >= len(bs) || as[i].Summary != bs[i].Summary {
			c.Differ++
			if c.FirstDifference < 0 {
				c.FirstDifference = i
			}
		}
	}
	return c, nil
}

func (h *fakeHost) Archive(_ context.Context, session string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.archived = append(h.archived, session)
	return nil
}

func (h *fakeHost) Purge(_ context.Context, session string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t, ok := h.replays[session]; ok && !t.gone {
		if !t.closed {
			return domain.Conflict("conflict.session_open", "open")
		}
		t.gone = true
		h.purged = append(h.purged, session)
	}
	h.broadcast()
	return nil
}

func (h *fakeHost) count(what *[]string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(*what)
}

// runFixture is the module over a fake host, its loop running.
type runFixture struct {
	*fixture
	n     int
	host  *fakeHost
	after func(time.Duration) <-chan time.Time
	stop  context.CancelFunc
	done  chan struct{}
}

func newRunFixture(t *testing.T, h *fakeHost, store *evalmem.Store) *runFixture {
	t.Helper()
	return newRunFixtureWith(t, h, store, &clock{t: T0}, nil)
}

// newRunFixtureWith is newRunFixture on clk, its timers after (nil: none
// fires).
func newRunFixtureWith(t *testing.T, h *fakeHost, store *evalmem.Store, clk *clock, after func(time.Duration) <-chan time.Time) *runFixture {
	t.Helper()
	f := newFixture(t)
	if store != nil {
		f.store = store
		_ = store.PutBenchmark(context.Background(), quality.Benchmark{App: "shop", Name: "smoke", Bands: quality.DefaultBands(), UpdatedAt: T0})
	}
	if after == nil {
		after = func(time.Duration) <-chan time.Time { return nil }
	}
	rf := &runFixture{fixture: f, host: h, after: after}
	m, err := quality.New(quality.Deps{Store: f.store, Blobs: f.blobs, Archiver: f.arch, Host: h, Node: "n1",
		Clock: clk, IDs: &ids{}, After: func(d time.Duration) <-chan time.Time { return rf.after(d) }})

	require.NoError(t, err)
	f.m = m
	rf.start(t)
	return rf
}

func (rf *runFixture) start(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	rf.stop, rf.done = cancel, make(chan struct{})
	go func() { defer close(rf.done); rf.m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-rf.done })
}

// settle waits until the run's goroutine has stopped.
func settle(t *testing.T, m *quality.Module, run string) {
	t.Helper()
	select {
	case <-m.Settled(run):
	case <-time.After(10 * time.Second):
		t.Fatalf("run %s did not settle", run)
	}
}

const lookupCheck = `{"slot":"recorded","call":"lookup","args":{"order":"A1"}}`
const shipsCheck = `{"slot":"sent","kind":"reply","match":"ships"}`

// a case cut from s1 at a position, until the subject's reply
func checked(name string, at int64) quality.Case {
	return quality.Case{Name: name, Origin: quality.Origin{Session: "s1", At: at}, Until: quality.Until{Kind: quality.UntilReply}}
}

// shipsEval is the app's eval of front's turns with the two checks: it
// passes (1) on the base's replay and fails (0) on brief's.
func shipsEval(t *testing.T, f *runFixture) quality.Eval {
	t.Helper()
	e, err := f.m.PutEval(context.Background(), "shop", "ops", "ships", quality.EvalBody{Matcher: json.RawMessage(`{"when":{"actor_ran":{"definition":"front"}}}`),
		Checks: []json.RawMessage{json.RawMessage(lookupCheck), json.RawMessage(shipsCheck)}})
	require.NoError(t, err)
	return e
}

// two arms: the base (revision 7) and an overlay changing the prompt
func twoArms(t *testing.T, f *runFixture) (quality.Arm, quality.Arm) {
	t.Helper()
	return quality.Arm{Name: quality.BaseArm, Revision: 7},
		quality.Arm{Name: "c1", Candidate: "c1", Revision: 7, Overlay: domain.Overlay{"prompt.style": json.RawMessage(`{"text":"brief"}`)}}
}

// planRun writes r planned, of benchmark smoke (what RunBenchmark or RunExperiment
// writes before it starts it), for StartRun.
func planRun(t *testing.T, f *runFixture, r quality.Run) (quality.Run, error) {
	t.Helper()
	f.n++
	r.ID, r.App, r.Status, r.CreatedAt, r.CreatedBy = fmt.Sprintf("run%02d", f.n), "shop", quality.RunPlanned, T0.Add(time.Duration(f.n)*time.Second), "ops"
	if r.Owner.Kind == "" {
		r.Owner = quality.OfBenchmark("smoke")
	}
	require.NoError(t, f.store.CreateRun(context.Background(), r))
	return r, nil
}

func detailFields(err error) []string {
	var out []string
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			out = append(out, d.Field)
		}
	}
	return out
}

// armsWith is the arms, baseline first.
func armsWith(baseline quality.Arm, arms ...quality.Arm) []quality.Arm {
	out := []quality.Arm{baseline}
	for _, a := range arms {
		if a.Name != baseline.Name {
			out = append(out, a)
		}
	}
	return out
}

// gradeOf is a replay's grade of eval (false: none).
func gradeOf(res quality.Replay, eval string) (quality.Grade, bool) {
	for _, g := range res.Grades {
		if g.Eval == eval {
			return g, true
		}
	}
	return quality.Grade{}, false
}

// valueOf is a replay's grade value of eval (-1: none taken).
func valueOf(t *testing.T, res quality.Replay, eval string) float64 {
	t.Helper()
	g, ok := gradeOf(res, eval)
	require.True(t, ok, "%s graded %+v", eval, res)
	require.NotNil(t, g.Value, "%+v", g)
	return *g.Value
}

// armOf is a summary's arm of name.
func armOf(t *testing.T, s quality.Summary, name string) quality.ArmSummary {
	t.Helper()
	for _, a := range s.Arms {
		if a.Arm == name {
			return a
		}
	}
	t.Fatalf("no arm %s in %+v", name, s)
	return quality.ArmSummary{}
}

// evalIn is an arm's summary of eval.
func evalIn(a quality.ArmSummary, eval string) quality.EvalSummary {
	for _, e := range a.Evals {
		if e.Eval == eval {
			return e
		}
	}
	return quality.EvalSummary{}
}

func summaryOf(t *testing.T, r quality.Run) quality.Summary {
	t.Helper()
	var s quality.Summary
	require.NoError(t, json.Unmarshal(r.Summary, &s), "%s", r.Summary)
	return s
}

// A run of two cases under two arms: each cell's replay imported from its
// case's prefix (the baseline's cell of a case first), marked with the
// run, the case and the arm, run to its until (reply), terminated, read,
// graded by the app's evals (the version pinned at the start), compared
// with the baseline cell, archived, then purged; the run is done with its
// summary's means per eval and arm.
func TestARunRunsItsCells(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	c1, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	c2, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("two", 14))
	require.NoError(t, err)
	e := shipsEval(t, f)
	base, brief := twoArms(t, f)
	planned, err := planRun(t, f, quality.Run{Cases: []string{c1.ID, c2.ID}, Arms: armsWith(base, brief, base)})
	require.NoError(t, err)

	started, err := f.m.StartRun(ctx, "shop", planned.ID, "olga")
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, started.Status)
	assert.Equal(t, "olga", started.StartedBy)
	assert.Equal(t, "n1", started.Node)
	assert.Equal(t, map[string]int{"ships": e.Version}, started.Evals, "the evals' versions, pinned at the start")
	_, err = f.m.StartRun(ctx, "shop", planned.ID, "olga")
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "a run starts once: %v", err)
	settle(t, f.m, planned.ID)

	run, err := f.m.GetRun(ctx, "shop", planned.ID)
	require.NoError(t, err)
	require.Equal(t, quality.RunDone, run.Status, "%+v", run)
	require.NotNil(t, run.DoneAt)
	results, err := f.m.Replays(ctx, "shop", run.ID)
	require.NoError(t, err)
	require.Len(t, results, 4)
	for _, res := range results {
		assert.Equal(t, quality.ReplayDone, res.State)
		assert.Empty(t, res.Session, "purged once its case's cells are graded")
		assert.Equal(t, quality.UntilMet, res.Until, "%+v", res)
		assert.Equal(t, quality.EndUntil, res.EndReason)
		assert.False(t, res.Failed)
		require.Len(t, res.Grades, 1, "the eval fired once, past the point")
		g := res.Grades[0]
		assert.Equal(t, run.ID, g.Run, "a run's grade")
		assert.Equal(t, res.Arm, g.Arm)
		assert.Greater(t, g.Slice.From, res.Point, "graded past the point")
		if res.Arm == base.Name {
			assert.Equal(t, 1.0, valueOf(t, res, "ships"), "%+v", g.Checks)
			assert.Empty(t, res.Compare, "the baseline is compared with no one")
			assert.Equal(t, int64(150), res.Meter.Get(domain.CounterCostMicros))
			continue
		}
		assert.Equal(t, 0.0, valueOf(t, res, "ships"), "%+v", g.Checks)
		var cmp quality.Comparison
		require.NoError(t, json.Unmarshal(res.Compare, &cmp))
		assert.Equal(t, base.Name, cmp.Baseline)
		assert.Equal(t, 2, cmp.Rows)
		assert.Equal(t, 2, cmp.Differ)
		assert.Equal(t, 0, cmp.FirstDifference)
		assert.Equal(t, int64(50), res.Meter.Get(domain.CounterCostMicros))
	}
	grades, err := f.m.ListGrades(ctx, "shop", "ships", quality.GradeFilter{Run: run.ID})
	require.NoError(t, err)
	assert.Len(t, grades, 4, "the replays' grades are the eval's grades")

	// the baseline's cell of a case started before the case's others
	for _, c := range []string{c1.ID, c2.ID} {
		assert.Less(t, slices.Index(h.starts, c+"/"+base.Name), slices.Index(h.starts, c+"/"+brief.Name), "%v", h.starts)
	}
	assert.Equal(t, 4, h.count(&h.archived))
	assert.Equal(t, 4, h.count(&h.purged))
	for _, tr := range h.replays {
		assert.Equal(t, run.ID, tr.spec.Labels["quality.run"])
		assert.Equal(t, domain.Until{Steps: quality.DefaultBackstop}, tr.spec.Until, "a reply's backstop")
		assert.Equal(t, quality.Base{Revision: 7}, tr.spec.Base, "the arm's revision")
	}

	s := summaryOf(t, run)
	assert.Equal(t, 4, s.Cells)
	assert.Equal(t, 4, s.Done)
	require.Len(t, s.Arms, 2)
	b, c := s.Arms[0], s.Arms[1]
	assert.Equal(t, base.Name, b.Arm)
	assert.True(t, b.Baseline)
	assert.Equal(t, []quality.EvalSummary{{Eval: "ships", Version: e.Version, Count: 2, Mean: 1}}, b.Evals)
	assert.Equal(t, int64(300), b.CostMicros)
	assert.Equal(t, &quality.CostSpread{Min: 150, Max: 150}, b.CostSpread)
	assert.Equal(t, int64(4), b.Steps)
	assert.Equal(t, "c1", c.Candidate)
	assert.Equal(t, []quality.EvalSummary{{Eval: "ships", Version: e.Version, Count: 2, Mean: 0}}, c.Evals)
	assert.Equal(t, int64(100), c.CostMicros)
	require.Len(t, s.Replays, 4)
	assert.Equal(t, map[string]int{"ships": e.Version}, s.Evals)
	assert.True(t, s.OK(), "no cell failed to run")
	assert.Empty(t, s.Ranked, "a run with no objective ranks nothing")
}

// The cells run at most the policy's parallelism at once.
func TestParallelismIsBounded(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	var cases []string
	for i := range 5 {
		c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked(fmt.Sprintf("c%d", i), int64(10+i)))
		require.NoError(t, err)
		cases = append(cases, c.ID)
	}
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: cases, Arms: []quality.Arm{base}, Policy: quality.Policy{Parallel: 2}})
	require.NoError(t, err)
	h.setHold(true)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	<-h.started
	<-h.started
	h.release()
	settle(t, f.m, r.ID)
	got, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunDone, got.Status)
	h.mu.Lock()
	defer h.mu.Unlock()
	assert.Equal(t, 2, h.maxLive, "two at once, never more")
	assert.Len(t, h.starts, 5)
}

// Each until (§5.4) as the run resolves it: steps is the cap reached,
// reply and turn the subject's reply and its turn's end, rest the replay at
// rest once its feed is spent, close and none the replay's own close; an
// until not met at rest with nothing left to feed ends at_rest.
func TestTheUntils(t *testing.T) {
	ctx := context.Background()
	given := func(items ...string) quality.Feed {
		f := quality.Feed{Kind: quality.FeedGiven}
		for _, it := range items {
			f.Items = append(f.Items, json.RawMessage(`"`+it+`"`))
		}
		return f
	}
	for name, tc := range map[string]struct {
		c          quality.Case
		until, end string
		fed, steps int
		cap        int64
	}{
		"steps":         {c: quality.Case{Origin: quality.Origin{Session: "s1", At: 12}, Until: quality.Until{Kind: quality.UntilSteps, Steps: 1}}, until: quality.UntilReached, end: quality.EndUntil, steps: 1, cap: 1},
		"reply":         {c: quality.Case{Origin: quality.Origin{Session: "s1", At: 12}, Until: quality.Until{Kind: quality.UntilReply, Steps: 3}}, until: quality.UntilMet, end: quality.EndUntil, steps: 2, cap: 3},
		"turn":          {c: quality.Case{Origin: quality.Origin{Session: "s1", At: 12}, Until: quality.Until{Kind: quality.UntilTurn}}, until: quality.UntilMet, end: quality.EndUntil, steps: 2, cap: quality.DefaultBackstop},
		"rest":          {c: quality.Case{Feed: given("hi", "and?"), Until: quality.Until{Kind: quality.UntilRest}}, until: quality.UntilMet, end: quality.EndUntil, fed: 2, steps: 4},
		"close":         {c: quality.Case{Feed: given("hi", "bye"), Until: quality.Until{Kind: quality.UntilClose}}, until: quality.UntilMet, end: quality.EndUntil, fed: 2, steps: 4},
		"none":          {c: quality.Case{Feed: given("bye"), Until: quality.Until{Kind: quality.UntilNone}}, until: quality.UntilNever, end: quality.EndClosed, fed: 1, steps: 2},
		"steps at rest": {c: quality.Case{Origin: quality.Origin{Session: "s1", At: 12}, Until: quality.Until{Kind: quality.UntilSteps, Steps: 5}}, until: "", end: quality.EndAtRest, steps: 2, cap: 5},
	} {
		t.Run(name, func(t *testing.T) {
			h := newFakeHost()
			f := newRunFixture(t, h, nil)
			tc.c.Name = name
			c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, tc.c)
			require.NoError(t, err)
			base, _ := twoArms(t, f)
			r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}, Policy: quality.Policy{Keep: true}})
			require.NoError(t, err)
			_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
			require.NoError(t, err)
			settle(t, f.m, r.ID)
			res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
			require.NoError(t, err)
			assert.Equal(t, tc.until, res.Until, "%+v", res)
			assert.Equal(t, tc.end, res.EndReason)
			assert.Equal(t, tc.fed, res.Fed)
			assert.Equal(t, tc.steps, int(res.Meter.Get(domain.CounterSteps)), "the steps past the point")
			assert.NotEmpty(t, res.Session, "kept")
			for _, tr := range h.replays {
				assert.Equal(t, tc.cap, tr.spec.Until.Steps, "the step cap behind it")
			}
		})
	}
}

// listedStore is the memory store with a hook run after a listing of
// running runs that found one: the moment between a booting module's
// listing of the runs to resume and its launch of them.
type listedStore struct {
	*evalmem.Store
	listed func()
}

func (s *listedStore) ListRuns(ctx context.Context, app string, f quality.RunFilter) ([]quality.Run, error) {
	runs, err := s.Store.ListRuns(ctx, app, f)
	if err == nil && f.Status == quality.RunRunning && len(runs) > 0 && s.listed != nil {
		s.listed()
	}
	return runs, err
}

// A run started while the module's boot is still listing the runs to
// resume runs once: a listing that read it running before its goroutine
// finished does not launch it again once it has. A second execution
// found the run done, took it for one cancelled from another node and let
// its kept replays go, so the result lost its session (TestTheUntils/steps
// on CI, 2026-11-08).
func TestARunStartedDuringTheResumeRunsOnce(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	h.appsGate = make(chan struct{})
	f := newFixture(t)
	listed, resume := make(chan struct{}), make(chan struct{})
	store := &listedStore{Store: f.store, listed: func() { close(listed); <-resume }}
	m, err := quality.New(quality.Deps{Store: store, Blobs: f.blobs, Archiver: f.arch, Host: h, Node: "n1",
		Clock: &clock{t: T0}, IDs: &ids{}, After: func(time.Duration) <-chan time.Time { return nil }})
	require.NoError(t, err)
	f.m = m
	rf := &runFixture{fixture: f, host: h}
	rf.start(t)

	c, err := m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, rf)
	r, err := planRun(t, rf, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}, Policy: quality.Policy{Keep: true}})
	require.NoError(t, err)
	h.setHold(true) // the replay's turns wait, so the run is running when listed
	_, err = m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	close(h.appsGate)
	<-listed // the resume read the run running
	h.release()
	settle(t, m, r.ID)
	kept, err := m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	require.NotEmpty(t, kept.Session, "kept")

	close(resume) // the resume launches what it listed
	<-m.Ready()
	settle(t, m, r.ID)
	res, err := m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, kept.Session, res.Session, "still kept")
	h.mu.Lock()
	assert.Len(t, h.starts, 1, "one replay")
	assert.Empty(t, h.purged, "nothing purged")
	h.mu.Unlock()
	got, err := m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunDone, got.Status)
}

// A cell that cannot start is a failed result, not a failed run, unless
// the policy fails fast: then the run fails with it and its replays go.
func TestACellThatCannotStart(t *testing.T) {
	ctx := context.Background()
	for _, failFast := range []bool{false, true} {
		t.Run(fmt.Sprint("fail fast ", failFast), func(t *testing.T) {
			h := newFakeHost()
			f := newRunFixture(t, h, nil)
			c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
			require.NoError(t, err)
			shipsEval(t, f)
			base, brief := twoArms(t, f)
			h.failing[brief.Name] = domain.Conflict("conflict.fork_incompatible", "the revision lacks front").WithRetryable(false)
			r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: armsWith(base, base, brief),
				Policy: quality.Policy{FailFast: failFast}})
			require.NoError(t, err)
			_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
			require.NoError(t, err)
			settle(t, f.m, r.ID)
			got, err := f.m.GetRun(ctx, "shop", r.ID)
			require.NoError(t, err)
			res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, brief.Name)
			require.NoError(t, err)
			assert.True(t, res.Failed)
			assert.Equal(t, "conflict.fork_incompatible: the revision lacks front", res.EndReason)
			if failFast {
				assert.Equal(t, quality.RunFailed, got.Status)
				assert.Contains(t, got.Error, "conflict.fork_incompatible")
			} else {
				assert.Equal(t, quality.RunDone, got.Status)
				s := summaryOf(t, got)
				assert.Equal(t, 1, s.Arms[1].Failed)
				assert.Equal(t, 1, evalIn(s.Arms[0], "ships").Count, "the baseline's cell graded")
				assert.False(t, s.OK())
			}
			assert.Equal(t, 1, h.count(&h.purged), "the baseline's replay goes")
		})
	}
}

// A case whose prefix file is gone (a delete of the case that failed after
// the file went, a purge) fails its cell with a plain reason that names the
// case and the missing file, not a bare not-found.
func TestACellOfACaseWhoseFileIsGone(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	shipsEval(t, f)
	base, _ := twoArms(t, f)
	ok, err := f.blobs.Delete(ctx, quality.Home("shop"), "art_"+c.Origin.Prefix)
	require.NoError(t, err)
	require.True(t, ok)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: armsWith(base, base)})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Contains(t, res.EndReason, "not_found.quality_prefix")
	assert.Contains(t, res.EndReason, c.ID, "the case")
	assert.Contains(t, res.EndReason, c.Origin.Prefix, "the missing file")
	assert.Contains(t, res.EndReason, "delete the case", "what to do")
}

// A cancelled run is cancelled at once, its running replays
// terminated and purged, their results marked cancelled.
func TestARunIsCancelled(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, brief := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: armsWith(base, base, brief)})
	require.NoError(t, err)
	h.setHold(true)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	replay := <-h.started
	got, err := f.m.CancelRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunCancelled, got.Status)
	assert.Equal(t, quality.EndCancelled, got.Error)
	settle(t, f.m, r.ID)
	h.mu.Lock()
	assert.Equal(t, []string{replay}, h.purged)
	assert.True(t, h.replays[replay].closed, "terminated")
	h.mu.Unlock()
	res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayDone, res.State)
	assert.True(t, res.Failed)
	assert.Equal(t, quality.EndCancelled, res.EndReason)
	assert.Empty(t, res.Session)
	_, err = f.m.CancelRun(ctx, "shop", r.ID)
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "a cancelled run is over: %v", err)

	// a planned run cancels too
	p, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}})
	require.NoError(t, err)
	got, err = f.m.CancelRun(ctx, "shop", p.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunCancelled, got.Status)
}

// A cancelled run keeps the summary of the cells it graded before the
// cancel: done of cells, the arm's grades and cost over the cells that
// finished; the cell left running is marked cancelled and counts in
// no total.
func TestACancelledRunKeepsTheSummaryOfItsScoredCells(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	h.onImport = func(n int) {
		if n == 2 {
			h.setHold(true) // the second case's replay waits
		}
	}
	f := newSpyFixture(t, h, nil)
	first, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	second, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("two", 12))
	require.NoError(t, err)
	shipsEval(t, f)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{first.ID, second.ID}, Arms: armsWith(base, base),
		Policy: quality.Policy{Parallel: 1}})
	require.NoError(t, err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	<-h.started
	<-h.started // the first case scored, the second's replay waiting
	got, err := f.m.CancelRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunCancelled, got.Status)
	settle(t, f.m, r.ID)

	got, err = f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunCancelled, got.Status)
	assert.Equal(t, quality.EndCancelled, got.Error)
	s := summaryOf(t, got)
	assert.Equal(t, 2, s.Cells)
	assert.Equal(t, 1, s.Done, "the cell scored before the cancel")
	require.Len(t, s.Arms, 1)
	assert.Equal(t, 1, s.Arms[0].Done)
	assert.Equal(t, 1, evalIn(s.Arms[0], "ships").Count, "its grade")
	assert.Equal(t, 0, s.Arms[0].Failed, "the cancelled cell counts in no total")
	assert.Positive(t, s.Arms[0].Steps)
	require.Len(t, s.Replays, 1)
	assert.Equal(t, first.ID, s.Replays[0].Case)

	res, err := f.m.Replay(ctx, "shop", r.ID, second.ID, base.Name)
	require.NoError(t, err)
	assert.True(t, res.Failed)
	assert.Equal(t, quality.EndCancelled, res.EndReason, "the cell left running is marked cancelled")
}

// A cell graded as the cancel lands (its grades taken, its replay being
// archived when the run is cancelled) reaches the cancelled run's summary:
// the summary is written on the cancelled run, not only on a running one.
func TestACellScoredAsTheCancelLandsReachesTheSummary(t *testing.T) {
	ctx := context.Background()
	h := newSpyHost()
	f := newSpyFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	shipsEval(t, f)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: armsWith(base, base)})
	require.NoError(t, err)
	h.onArchive = func(string) {
		got, err := f.m.CancelRun(ctx, "shop", r.ID)
		assert.NoError(t, err)
		assert.Equal(t, quality.RunCancelled, got.Status)
	}
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	settle(t, f.m, r.ID)

	got, err := f.m.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunCancelled, got.Status)
	assert.Equal(t, quality.EndCancelled, got.Error)
	require.NotEmpty(t, got.Summary, "the summary is written")
	s := summaryOf(t, got)
	assert.Equal(t, 1, s.Cells)
	assert.Equal(t, 1, s.Done, "the cell graded")
	assert.Equal(t, 1, evalIn(s.Arms[0], "ships").Count)
	assert.Positive(t, s.Arms[0].Steps)
	res, err := f.m.Replay(ctx, "shop", r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.False(t, res.Failed, "scored, not cancelled")
	assert.Empty(t, res.Session, "its replay let go")
}

// Keep archives the replays and keeps them; dropping the run purges them,
// its records staying with no session.
func TestKeepAndDrop(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	shipsEval(t, f)
	base, brief := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: armsWith(base, base, brief), Policy: quality.Policy{Keep: true}})
	require.NoError(t, err)
	err = f.m.DropRun(ctx, "shop", r.ID)
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "a run is dropped once it is over: %v", err)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	settle(t, f.m, r.ID)
	assert.Equal(t, 2, h.count(&h.archived))
	assert.Equal(t, 0, h.count(&h.purged), "kept")
	results, err := f.m.Replays(ctx, "shop", r.ID)
	require.NoError(t, err)
	for _, res := range results {
		assert.NotEmpty(t, res.Session)
	}

	_, _, err = serve(t, f.m, http.MethodDelete, "/experiments/x1/runs/"+r.ID, "")
	assert.True(t, domain.HasCode(err, quality.CodeRunNotFound), "a run is reached under its own owner: %v", err)
	code, _, err := serve(t, f.m, http.MethodDelete, "/benchmarks/smoke/runs/"+r.ID, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusNoContent, code)
	assert.Equal(t, 2, h.count(&h.purged))
	results, err = f.m.Replays(ctx, "shop", r.ID)
	require.NoError(t, err)
	for _, res := range results {
		assert.Empty(t, res.Session)
		assert.NotEmpty(t, res.Grades, "the grades stay")
	}
}

// A node that stops mid-run leaves it running, its cell's result running
// with its replay; the node that boots again resumes it: the cell goes on
// with the same replay, and the run is done.
func TestARunIsResumed(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	store := evalmem.New()
	f := newRunFixture(t, h, store)
	c, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	base, _ := twoArms(t, f)
	r, err := planRun(t, f, quality.Run{Cases: []string{c.ID}, Arms: []quality.Arm{base}})
	require.NoError(t, err)
	h.setHold(true)
	_, err = f.m.StartRun(ctx, "shop", r.ID, "ops")
	require.NoError(t, err)
	replay := <-h.started
	f.stop()
	<-f.done
	got, err := store.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunRunning, got.Status, "left running")
	res, err := store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.ReplayRunning, res.State)
	assert.Equal(t, replay, res.Session)

	again := newRunFixture(t, h, store)
	<-again.m.Ready()
	h.release()
	settle(t, again.m, r.ID)
	got, err = store.GetRun(ctx, "shop", r.ID)
	require.NoError(t, err)
	assert.Equal(t, quality.RunDone, got.Status, "%+v", got)
	res, err = store.GetReplay(ctx, r.ID, c.ID, base.Name)
	require.NoError(t, err)
	assert.Equal(t, quality.UntilMet, res.Until)
	assert.Len(t, h.starts, 1, "the same replay")
}

// A run's cancel through the routes, under its benchmark; a given item that
// is neither a text nor a message is refused at the case.
func TestTheRunRoutes(t *testing.T) {
	ctx := context.Background()
	h := newFakeHost()
	f := newRunFixture(t, h, nil)
	_, err := f.m.CreateCase(ctx, "shop", "ops", smoke, checked("one", 12))
	require.NoError(t, err)
	_, err = f.m.PutBenchmark(ctx, "shop", "ops", "smoke", quality.BenchmarkBody{})
	require.NoError(t, err)
	h.setHold(true)
	code, out, err := serve(t, f.m, http.MethodPost, "/benchmarks/smoke/runs", `{"label":"nightly","policy":{"parallel":2}}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusAccepted, code)
	assert.Equal(t, "running", out["status"])
	assert.Equal(t, "ops", out["started_by"])
	id := out["id"].(string)
	<-h.started
	code, out, err = serve(t, f.m, http.MethodPost, "/benchmarks/smoke/runs/"+id+"/cancel", "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "cancelled", out["status"])
	settle(t, f.m, id)
	_, _, err = serve(t, f.m, http.MethodPost, "/benchmarks/smoke/runs/"+id+"/cancel", "")
	assert.True(t, domain.HasCode(err, quality.CodeRunStatus), "a cancelled run: %v", err)
	_, _, err = serve(t, f.m, http.MethodPost, "/benchmarks/smoke/runs", `{"vibes":1}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "bad", Feed: quality.Feed{Items: []json.RawMessage{json.RawMessage(`{"say":"hi"}`)}}})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = f.m.CreateCase(ctx, "shop", "ops", smoke, quality.Case{Name: "ok", Feed: quality.Feed{Items: []json.RawMessage{json.RawMessage(`{"text":"hi","root":"front","participant":"pat"}`)}}})
	assert.NoError(t, err)
}
