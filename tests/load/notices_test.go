package load_test

// What a load run records of the work notices, per node, so one run says
// whether the Postgres watch dropped any. Nothing here is asserted and
// nothing wraps the nodes' stores: the nodes boot as they always did.
//
//	sent    what the server sent. The harness's own LISTEN connection on the
//	        channel the store listens on counts every notification (a loop
//	        that does nothing else, so it never drops). The server sends every
//	        listener on a channel the same notifications, so while a node's
//	        watch is never lost, what its listener was sent equals this.
//	        That is the assumption; the node's own watch_lost and
//	        watch_restored events check it, and a line whose node lost its
//	        watch says its count is not to be trusted.
//	handed  what the node's dispatcher took off the store's channel: the
//	        node's own counter arbor.runtime.notices (runtime noticeEvent: one
//	        increment for every notice taken, by notice.outcome: resident woken,
//	        linger joined, deferred because the node was full, linger started),
//	        read from each node's GET /v1/admin/metrics. It is in process and
//	        exact. Each node keeps its own telemetry, so its metrics are its own
//	        (TestEachNodeServesItsOwnNoticeCounter).
//	events  the same notices as the node's notice EVENTS tell them, a second
//	        figure: every notice becomes exactly one notice event, like events
//	        in a row are written as one with a count, and the sum of the counts
//	        is read from the node's notices window. The events go through a
//	        queue of 1,024 that drops its oldest silently (activity.go), so they
//	        can be fewer than the metric; where they differ the report says so.
//	dropped sent - handed: notices the server sent that the node's dispatcher
//	        never took and the watch did not merge into one it handed: what the
//	        store's watch lost (K-57: it lost them at its full 256-slot channel
//	        until the watch became a set that is never full; a merge is not a loss).
//
// Each is read as a delta over one window: a first reading when the nodes
// have booted and the app is published (before the drive), a second after
// the drive, each read until two consecutive readings are equal. The window's
// edges leave this imprecision: a notice the server has sent but the node has
// not yet taken (in flight in the connection or the channel) at a reading is
// in sent and not in handed there, and lands in the other reading's delta
// for the node but not for sent if sent had already been read; and a notice
// raised after the second reading is in neither. Equal consecutive readings
// show that nothing moved between two reads, not that nothing is in flight.
// The metric has no such queue, and a notice is counted before anything it
// leads to.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	noderuntime "github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// workChannel is the channel the Postgres store's WatchWork listens on
// (store/postgres/coordination.go; the payload is {agent_id, session_id,
// node_hint, seq}, store/postgres/sql/002_procs.sql _notify_work).
const workChannel = "agent_work"

// noticeWindowLen is the entries a node's two event windows are let hold in
// a measurement (Config.NodeEventsMaxLen; the default is 500, which a run of
// thousands of turns trims). It bounds a view the node writes and reads
// nothing from.
const noticeWindowLen = 1_000_000

// settleGuard is the longest a reading is repeated before the window is
// said not to have settled.
const settleGuard = 30 * time.Second

// noticeListener counts the notifications of one channel on its own
// connection.
type noticeListener struct {
	total  atomic.Int64
	mu     sync.Mutex
	hints  map[string]int64
	cancel context.CancelFunc
	done   chan struct{}
}

// listenWork opens a connection with cfg (the nodes' own: the pool's),
// LISTENs on channel and counts until stop.
func listenWork(ctx context.Context, cfg *pgx.ConnConfig, channel string) (*noticeListener, error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		_ = conn.Close(ctx)
		return nil, err
	}
	lctx, cancel := context.WithCancel(context.Background())
	l := &noticeListener{hints: map[string]int64{}, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(l.done)
		defer func() {
			cctx, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			_ = conn.Close(cctx)
		}()
		for {
			n, err := conn.WaitForNotification(lctx)
			if err != nil {
				return
			}
			var p struct {
				NodeHint string `json:"node_hint"`
			}
			_ = json.Unmarshal([]byte(n.Payload), &p)
			l.mu.Lock()
			l.hints[p.NodeHint]++
			l.mu.Unlock()
			l.total.Add(1)
		}
	}()
	return l, nil
}

func (l *noticeListener) sent() (int64, map[string]int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := make(map[string]int64, len(l.hints))
	for k, v := range l.hints {
		h[k] = v
	}
	return l.total.Load(), h
}

func (l *noticeListener) stop() {
	l.cancel()
	<-l.done
}

// windowTally is what one node's two event windows say, read from a cursor
// on: the notice events by outcome, the node's other events by kind.
type windowTally struct {
	cursorN, cursorE   string
	entriesN, entriesE int
	outcome            map[string]int64 // notice events by outcome, each as many as its count
	resident           map[string]int64 // the resident outcome by the phase the resident was in
	kinds              map[string]int64 // the events window by kind, each as many as its count
	pollClaimed        int64            // the claims the poll's events say they started
	watchLost          map[string]int
	watchRestored      map[string]int
}

func newWindowTally() *windowTally {
	return &windowTally{cursorN: "0-0", cursorE: "0-0", outcome: map[string]int64{}, resident: map[string]int64{}, kinds: map[string]int64{},
		watchLost: map[string]int{}, watchRestored: map[string]int{}}
}

// countOf is how many events an entry stands for: its count field, 1 when
// it has none.
func countOf(e domain.NodeEvent) int64 {
	if c := e.Fields[domain.NodeFieldCount]; c != "" {
		var n int64
		if _, err := fmt.Sscan(c, &n); err == nil && n > 0 {
			return n
		}
	}
	return 1
}

// addNotices counts entries of the notices window.
func (w *windowTally) addNotices(entries []usecase.NodeEventEntry) {
	for _, e := range entries {
		w.entriesN++
		if e.Kind != domain.NodeEventNotice {
			continue
		}
		c := countOf(e.NodeEvent)
		out := e.Fields[domain.NodeFieldOutcome]
		w.outcome[out] += c
		if out == domain.NoticeResident {
			w.resident[e.Fields[domain.NodeFieldState]] += c
		}
	}
}

// addEvents counts entries of the events window.
func (w *windowTally) addEvents(entries []usecase.NodeEventEntry) {
	for _, e := range entries {
		w.entriesE++
		w.kinds[e.Kind] += countOf(e.NodeEvent)
		switch e.Kind {
		case domain.NodeEventPoll:
			var n int64
			if _, err := fmt.Sscan(e.Fields[domain.NodeFieldClaimed], &n); err == nil {
				w.pollClaimed += n
			}
		case domain.NodeEventWatchLost:
			w.watchLost[e.Fields[domain.NodeFieldWatch]]++
		case domain.NodeEventWatchRestored:
			w.watchRestored[e.Fields[domain.NodeFieldWatch]]++
		}
	}
}

func (w *windowTally) handed() int64 {
	var n int64
	for _, c := range w.outcome {
		n += c
	}
	return n
}

// eventReader is ReadNodeEvents.Do.
type eventReader func(ctx context.Context, q usecase.ReadNodeEventsQuery) (usecase.ReadNodeEventsResult, error)

// drain reads everything either window holds past its cursor.
func (w *windowTally) drain(ctx context.Context, node string, read eventReader) error {
	for _, win := range []struct {
		name   string
		cursor *string
		add    func([]usecase.NodeEventEntry)
	}{
		{domain.NodeWindowNotices, &w.cursorN, w.addNotices},
		{domain.NodeWindowEvents, &w.cursorE, w.addEvents},
	} {
		for {
			res, err := read(ctx, usecase.ReadNodeEventsQuery{Node: node, Window: win.name, After: *win.cursor, Limit: usecase.MaxNodeEventsLimit})
			if err != nil {
				return fmt.Errorf("read the %s window of %s: %w", win.name, node, err)
			}
			win.add(res.Events)
			*win.cursor = res.Next
			if len(res.Events) < usecase.MaxNodeEventsLimit {
				break
			}
		}
	}
	return nil
}

func (w *windowTally) snapshot() windowTally {
	c := *w
	c.outcome, c.resident, c.kinds = copyCounts(w.outcome), copyCounts(w.resident), copyCounts(w.kinds)
	c.watchLost, c.watchRestored = copyInts(w.watchLost), copyInts(w.watchRestored)
	return c
}

func copyCounts(m map[string]int64) map[string]int64 {
	o := make(map[string]int64, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

func copyInts(m map[string]int) map[string]int {
	o := make(map[string]int, len(m))
	for k, v := range m {
		o[k] = v
	}
	return o
}

func subCounts(a, b map[string]int64) map[string]int64 {
	o := map[string]int64{}
	for k, v := range a {
		if d := v - b[k]; d != 0 {
			o[k] = d
		}
	}
	return o
}

// noticeReading is one reading of the window: what the server sent (nil
// listener: not read), and each node's tally.
type noticeReading struct {
	sent     int64
	hints    map[string]int64
	tallies  []windowTally
	counters []map[string]int64 // each node's arbor.runtime.notices by outcome
}

func (r noticeReading) key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d", r.sent)
	for i, t := range r.tallies {
		fmt.Fprintf(&b, "|%d/%d/%d", t.handed(), t.entriesN, t.entriesE)
		if i < len(r.counters) {
			fmt.Fprintf(&b, "/%d", sumCounts(r.counters[i]))
		}
	}
	return b.String()
}

// sumCounts is the notices the dispatcher took: every outcome but merged,
// which counts notices the watch folded into one it handed over.
func sumCounts(m map[string]int64) int64 {
	var n int64
	for o, v := range m {
		if o != domain.NoticeMerged {
			n += v
		}
	}
	return n
}

// noticeCounts is the notice counter by outcome in the body of GET
// /v1/admin/metrics, summed over the series that carry it.
func noticeCounts(body io.Reader) (map[string]int64, error) {
	var got struct {
		Metrics []telemetry.Metric `json:"metrics"`
	}
	if err := json.NewDecoder(body).Decode(&got); err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, m := range got.Metrics {
		if m.Name == telemetry.MetricRuntimeNotices {
			out[m.Attributes[string(telemetry.KeyNoticeOutcome)]] += int64(m.Value)
		}
	}
	return out, nil
}

// readNoticeCounters reads each node's own GET /v1/admin/metrics.
func readNoticeCounters(ctx context.Context, nodes []*arbortest.Node) ([]map[string]int64, error) {
	var all []map[string]int64
	for _, n := range nodes {
		who := n.Identity("notice-reader", domain.AudienceEmployee, domain.ScopeAdminRead)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+"/v1/admin/metrics", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+who.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("read %s's metrics: %w", n.App.Cfg.NodeID, err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("read %s's metrics: %s", n.App.Cfg.NodeID, resp.Status)
		}
		c, err := noticeCounts(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s's metrics: %w", n.App.Cfg.NodeID, err)
		}
		all = append(all, c)
	}
	return all, nil
}

// noticeWatch reads the notices of a run's nodes.
type noticeWatch struct {
	nodes   []*arbortest.Node
	tallies []*windowTally
	ln      *noticeListener // nil when the store is not Postgres
}

// startNotices opens the listener (when the nodes' store is Postgres, pool)
// and the tallies. The listener must be open before the drive.
func startNotices(ctx context.Context, nodes []*arbortest.Node) (*noticeWatch, error) {
	w := &noticeWatch{nodes: nodes}
	for range nodes {
		w.tallies = append(w.tallies, newWindowTally())
	}
	if pool := pgPool(nodes[0]); pool != nil {
		ln, err := listenWork(ctx, pool.Config().ConnConfig, workChannel)
		if err != nil {
			return nil, fmt.Errorf("listen on %s: %w", workChannel, err)
		}
		w.ln = ln
	}
	return w, nil
}

func (w *noticeWatch) stop() {
	if w.ln != nil {
		w.ln.stop()
	}
}

// read flushes every node's counted run and reads what it wrote.
func (w *noticeWatch) read(ctx context.Context) (noticeReading, error) {
	var r noticeReading
	if w.ln != nil {
		r.sent, r.hints = w.ln.sent()
	}
	for i, n := range w.nodes {
		n.App.Node.FlushEvents()
		if err := w.tallies[i].drain(ctx, n.App.Cfg.NodeID, n.App.ReadNodeEvents.Do); err != nil {
			return r, err
		}
		r.tallies = append(r.tallies, w.tallies[i].snapshot())
	}
	var err error
	if r.counters, err = readNoticeCounters(ctx, w.nodes); err != nil {
		return r, err
	}
	return r, nil
}

// settle reads until two consecutive readings are equal, with no sleep: a
// reading is itself a flush and a read of the stores. false when guard ran
// out first (the last reading is returned all the same).
func (w *noticeWatch) settle(ctx context.Context, guard time.Duration) (noticeReading, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, guard)
	defer cancel()
	return settleReadings(ctx, w.read)
}

func settleReadings(ctx context.Context, read func(context.Context) (noticeReading, error)) (noticeReading, bool, error) {
	prev, err := read(ctx)
	if err != nil {
		return prev, false, err
	}
	for {
		if ctx.Err() != nil {
			return prev, false, nil
		}
		cur, err := read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return prev, false, nil
			}
			return prev, false, err
		}
		if cur.key() == prev.key() {
			return cur, true, nil
		}
		prev = cur
	}
}

// NodeNotices is what one node's run says of the work notices (the delta
// between the two readings, except where it says otherwise).
type NodeNotices struct {
	Node string `json:"node"`
	// Sent is what the server sent the harness's listener, the same for
	// every node of a database; nil where the store is not Postgres.
	Sent       *int64           `json:"sent,omitempty"`
	SentByHint map[string]int64 `json:"sent_by_node_hint,omitempty"`
	// Handed is the node's notice counter (arbor.runtime.notices); ByOutcome
	// says how it split. EventHanded and EventByOutcome are the same notices
	// as the node's notice events count them, a second figure;
	// ResidentStates is the resident outcome by the phase, from the events.
	Handed int64 `json:"handed"` // taken: every outcome but merged
	// Merged is the notices the watch folded into one it handed over
	// (outcome merged of the same counter); sent = handed + merged.
	Merged         int64            `json:"merged"`
	ByOutcome      map[string]int64 `json:"by_outcome"`
	EventHanded    int64            `json:"events_handed"`
	EventByOutcome map[string]int64 `json:"events_by_outcome"`
	Disagreement   string           `json:"disagreement,omitempty"`
	ResidentStates map[string]int64 `json:"resident_by_phase,omitempty"`
	// Dropped is Sent - Handed - Merged; nil when Sent is nil.
	Dropped *int64 `json:"dropped,omitempty"`
	// WatchOpens is 1 plus the work watch's restorations (over the node's
	// whole life); WatchLost its losses over the node's whole life.
	WatchOpens int `json:"watch_opens"`
	WatchLost  int `json:"watch_lost"`
	// Settled says both readings were repeated until two agreed.
	Settled bool `json:"settled"`
	// Events are the node's other events in the window by kind, each as
	// many as its count; PollClaimed the claims the poll events say.
	Events      map[string]int64 `json:"events"`
	PollClaimed int64            `json:"poll_claimed"`
	// ResidentsEnd, LingeringEnd: the table at the end of the run.
	ResidentsEnd int `json:"residents_end"`
	LingeringEnd int `json:"lingering_end"`
	// WindowEntries is what the notices and events windows held at the end,
	// against the cap they were let grow to.
	WindowEntries int `json:"window_entries"`
	WindowCap     int `json:"window_cap"`
	// The node's configuration as the harness boots it.
	MaxResidents  int    `json:"max_residents"`
	IdleHibernate int64  `json:"idle_hibernate_ms"`
	PollInterval  int64  `json:"poll_interval_ms"`
	LeaseTTL      int64  `json:"lease_ttl_ms"`
	Why           string `json:"verdict"`
}

// NoticeRecord is a run's work notices, per node.
type NoticeRecord struct {
	Nodes []NodeNotices `json:"nodes"`
}

// noticeRecord is the delta between two readings, per node. cfgOf gives a
// node's boot configuration; ends the table at the end of the run.
func noticeRecord(nodes []*arbortest.Node, first, last noticeReading, settled bool) *NoticeRecord {
	rec := &NoticeRecord{}
	for i, n := range nodes {
		a, b := first.tallies[i], last.tallies[i]
		nn := NodeNotices{
			Node: n.App.Cfg.NodeID, EventHanded: b.handed() - a.handed(), EventByOutcome: subCounts(b.outcome, a.outcome),
			Handed: sumCounts(last.counters[i]) - sumCounts(first.counters[i]), ByOutcome: subCounts(last.counters[i], first.counters[i]),
			Merged:         last.counters[i][domain.NoticeMerged] - first.counters[i][domain.NoticeMerged],
			ResidentStates: subCounts(b.resident, a.resident), Events: subCounts(b.kinds, a.kinds), PollClaimed: b.pollClaimed - a.pollClaimed,
			WatchLost: b.watchLost["work"], WatchOpens: 1 + b.watchRestored["work"],
			Settled: settled, ResidentsEnd: n.App.Node.Residents(), LingeringEnd: len(n.App.Node.Reflection().Lingering),
			WindowEntries: max(b.entriesN, b.entriesE), WindowCap: noticeWindowLen,
		}
		cfg := noderuntime.DefaultConfig(nn.Node)
		nn.MaxResidents, nn.IdleHibernate = cfg.MaxResidents, cfg.IdleHibernate.Milliseconds()
		nn.PollInterval, nn.LeaseTTL = cfg.PollInterval.Milliseconds(), n.App.Cfg.LeaseTTL.Milliseconds()
		if last.hints != nil {
			nn.SentByHint = subCounts(last.hints, first.hints)
			s := last.sent - first.sent
			nn.Sent = &s
			d := s - nn.Handed - nn.Merged
			nn.Dropped = &d
		}
		nn.Why = nn.verdict()
		nn.Disagreement = nn.disagreement()
		rec.Nodes = append(rec.Nodes, nn)
	}
	return rec
}

// verdict is the node's line, in plain words, saying so when its sent count
// is not to be trusted.
func (n NodeNotices) verdict() string {
	if n.Sent == nil {
		return fmt.Sprintf("%s: the store is not Postgres, so there is no sent count; the node's dispatcher took %d notices", n.Node, n.Handed)
	}
	var doubts []string
	if n.WatchLost > 0 || n.WatchOpens != 1 {
		doubts = append(doubts, fmt.Sprintf("the node's work watch was lost %d times and opened %d times, so what its listener was sent is not what the harness's was", n.WatchLost, n.WatchOpens))
	}
	if !n.Settled {
		doubts = append(doubts, "the readings did not settle within their guard")
	}
	if *n.Dropped < 0 {
		doubts = append(doubts, fmt.Sprintf("the node handed %d more than the harness's listener was sent", -*n.Dropped))
	}
	var line string
	switch {
	case *n.Dropped <= 0:
		line = fmt.Sprintf("the Postgres watch dropped none of %d notices on %s", *n.Sent, n.Node)
	default:
		line = fmt.Sprintf("the Postgres watch dropped %d of %d notices on %s", *n.Dropped, *n.Sent, n.Node)
	}
	if len(doubts) > 0 {
		return line + " (NOT TO BE TRUSTED: " + strings.Join(doubts, "; ") + ")"
	}
	return line
}

// disagreement is the line saying where the node's events and its counter
// differ, "" where they agree.
func (n NodeNotices) disagreement() string {
	switch {
	case n.EventHanded < n.Handed:
		return fmt.Sprintf("%s: the metric counted %d notices, the node's events %d: %d events never reached the window", n.Node, n.Handed, n.EventHanded, n.Handed-n.EventHanded)
	case n.EventHanded > n.Handed:
		return fmt.Sprintf("%s: the metric counted %d notices, the node's events %d: %d more events than the metric counted", n.Node, n.Handed, n.EventHanded, n.EventHanded-n.Handed)
	}
	return ""
}

// noticeMarkdown is the record's section of the day's report, "" for none.
func noticeMarkdown(rows []noticeRun) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n### Work notices, per node (the window between the start of the drive and its settle)\n\n")
	b.WriteString("`sent` is what the server sent a LISTEN connection of the harness's own on `agent_work`; `handed` is the node's own counter `arbor.runtime.notices` (one for every notice its dispatcher takes off the store's channel, by outcome, read from the node's metrics, and the outcome columns come from it too; `merged` is not counted in it); `merged` is the notices the watch folded into one it handed over (the same counter's outcome `merged`: notices for an actor and hint already waiting); `events` is the same notices as the node's notice events count them, a second figure (the events' queue can drop silently, so it can be fewer); `dropped` is `sent` less `handed` less `merged`, what the watch lost (none, since K-57: a run asserts it is zero on every node whose count is to be trusted). Each is read until two readings agree. Assumptions and the window's edges are in the Method notes. A line says so when its count is not to be trusted.\n\n")
	b.WriteString("| config | sessions x turns | model | run | node | sent | handed | merged | events | dropped | watch opens | resident | linger joined | deferred (full) | linger started | residents at end / max | idle hold | poll | lease |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	var lines []string
	for _, r := range rows {
		for _, n := range r.rec.Nodes {
			sent, dropped := "n/a", "n/a"
			if n.Sent != nil {
				sent, dropped = fmt.Sprint(*n.Sent), fmt.Sprint(*n.Dropped)
			}
			fmt.Fprintf(&b, "| %s | %d x %d | %s | %d | %s | %s | %d | %d | %d | %s | %d | %d | %d | %d | %d | %d / %d | %dms | %dms | %dms |\n", r.config, r.sessions, r.turns, r.latency, r.run, n.Node, sent, n.Handed, n.Merged, n.EventHanded, dropped, n.WatchOpens,
				n.ByOutcome[domain.NoticeResident], n.ByOutcome[domain.NoticeLingerJoined], n.ByOutcome[domain.NoticeDeferredFull], n.ByOutcome[domain.NoticeLingerStarted],
				n.ResidentsEnd, n.MaxResidents, n.IdleHibernate, n.PollInterval, n.LeaseTTL)
			lines = append(lines, fmt.Sprintf("- %s, %d x %d, model %s, run %d: %s", r.config, r.sessions, r.turns, r.latency, r.run, n.Why))
			if n.Disagreement != "" {
				lines = append(lines, fmt.Sprintf("- %s, %d x %d, model %s, run %d: %s", r.config, r.sessions, r.turns, r.latency, r.run, n.Disagreement))
			}
		}
	}
	b.WriteString("\n" + strings.Join(lines, "\n") + "\n")
	return b.String()
}

// noticeRun is one run's record with what names it.
type noticeRun struct {
	config   string
	sessions int
	turns    int
	latency  string
	run      int
	rec      *NoticeRecord
}

// noticeNotes are the Method notes a run with notices carries.
func noticeNotes(pg bool, nodes int) []string {
	notes := []string{
		"work notices: per node, handed = the node's own counter arbor.runtime.notices (one for every notice its dispatcher takes off the store's channel, by outcome), read from its GET /v1/admin/metrics; events = the sum of the counts of the node's notice events, a second figure, which can be fewer (the events' queue of 1,024 drops its oldest silently) and the report says where it is; both of the node's event windows are let hold " + fmt.Sprint(noticeWindowLen) + " entries (Config.NodeEventsMaxLen; the default 500 would trim a run) so the event figure is whole, a view the node writes and reads nothing from: the node's behaviour is otherwise as before",
		"work notices: each figure is a delta between a reading before the drive and one after it and its settle, each repeated until two consecutive readings agree (a reading flushes the node's counted run first); a notice in flight at a reading (sent, not yet taken) falls in the next window or in neither, so a few notices of difference at the edges are not drops",
	}
	if pg {
		notes = append(notes, "work notices: sent = the notifications a LISTEN connection of the harness's own, opened with the nodes' pool config before the drive, was sent on agent_work; the server sends every listener the same notifications, so a node's listener was sent the same count while its watch was never lost (assumed; a node whose work watch was lost, or opened more than once, is said not to be trusted in its line); the watch keeps a set of the notices not yet taken, by actor and hint, that is never full: a notice for a key already waiting is merged into it and counted, so sent = handed + merged")
		if nodes > 1 {
			notes = append(notes, "work notices: both nodes' watches are sent every notice on the database, whichever node hint it carries")
		}
	}
	return notes
}
