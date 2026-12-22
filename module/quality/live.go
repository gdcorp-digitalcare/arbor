package quality

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/quality/match"
)

// The live reading (docs/2026-11-08-design-eval-v2.md §4 "When a monitor grades",
// §6): a monitor that is on follows every live session its filter admits
// at the session's open. The module is told of the session before the
// kernel writes it (SessionFollows pins the module on the session, so it
// hears the session as a declared module does; SessionOpening opens the
// follow), reads the session's ledger from the follow's cursor (the
// Sessions read the root hands it), feeds each monitor's evals' matchers
// a row at a time (match.Stream) and, on a slice completed, records a
// match. The sample and the ceiling decide at grading time, after the
// match: the matcher runs on every admitted session, so what was matched
// and what was not graded are counted (what was graded, and its cost, are
// the monitor's grades: their source is it). A match is graded when its
// monitor's trigger says (on the match; after a delay since it; once the
// session has been quiet; at its close): a due grade, fired by the
// module's node service under a lease, one node grading it, a restart
// resuming it (PassMonitors). A session's close pulls its due grades
// forward; nothing waits on a closed session.
//
// The ledger has no ephemeral stream of its own (the ephemeral store
// carries each actor's outbox, its deltas, its context), and the matcher
// reads every actor's rows, so the follow reads the kernel's ledger by
// position from its cursor: the outbound module's catch-up read, here the
// only read. A node that lost the matcher's state (a restart, another
// node's lease run out) reads the session again from its start: a match
// is written once by its key, so what was recorded is not recorded twice.

// Sessions is how the module reads the app's sessions beside the kernel
// (the root hands it over the node's stores): the ledger of one by
// position, its actors, and the listing finding matches prefilters on.
type Sessions interface {
	// Since is session's ledger rows past after, in position order, at
	// most limit, each step row with its step (domain.Ledger.LedgerSince);
	// not_found.session for a session the node does not have.
	Since(ctx context.Context, session string, after int64, limit int) ([]domain.LedgerEntry, error)
	// Actors is session's actors (its roots and their descendants).
	Actors(ctx context.Context, session string) ([]domain.Agent, error)
	// List is app's sessions the query holds (finding matches' prefilter
	// on the session's columns), newest first.
	List(ctx context.Context, app string, q SessionQuery) ([]domain.Session, error)
}

// SessionQuery is a prefilter on a session's columns: its revision (0
// any), its ingress ("" any), its partition ("" any), its labels (each
// held), open (true: open only; false: closed or archived only; nil
// both), created in [Since, Until) (zero: no bound), at most Limit (0:
// the reader's bound).
type SessionQuery struct {
	Revision  int
	Ingress   string
	Partition string
	Labels    map[string]string
	Open      *bool
	Since     time.Time
	Until     time.Time
	Limit     int
}

// The live reading's defaults.
const (
	DefaultMonitorPoll = 2 * time.Second
	DefaultLeaseTTL    = 30 * time.Second
	// readBatch bounds the rows one read of a follow takes.
	readBatch = 500
	// dueBatch bounds the due grades one pass settles.
	dueBatch = 100
	// MaxGradeAttempts is how many times a due grade that could not be
	// taken is tried before it fails.
	MaxGradeAttempts = 5
	// gradeBackoff is the wait before a failed due grade is tried again.
	gradeBackoff = time.Minute
	// FollowOrphanAge is how old a follow of a session the node does not
	// have must be before it is dropped: the follow is opened before the
	// kernel writes the session, so a pass in between finds none yet (the
	// creation is under way), and only a follow older than this is one of
	// a creation that failed.
	FollowOrphanAge = time.Minute
)

// CodeUndrained is the refusal of an archive or a purge of a session
// whose monitors have not read it through or graded what is due of it.
const CodeUndrained = "conflict.quality_undrained"

// followDecl is the declaration a followed session pins (uses.quality):
// the monitors that admitted it and its labels at the open.
type followDecl struct {
	Monitors []string          `json:"monitors"`
	Labels   map[string]string `json:"labels,omitempty"`
}

var (
	_ module.SessionFollower = (*Module)(nil)
	_ module.SessionOpener   = (*Module)(nil)
	_ module.SessionDrainer  = (*Module)(nil)
)

// SessionFollows pins the module on a live session the app's monitors
// that are on admit (by its revision, its partition and its ingress, read
// at the open): the monitors and the labels it opens with. A replay, a
// judge's session and a session no monitor admits pin nothing.
func (m *Module) SessionFollows(ctx context.Context, s module.SessionRef, labels map[string]string) (module.Declared, error) {
	if s.Kind == domain.SessionReplay || labels[LabelRole] != "" {
		return nil, nil
	}
	ms, err := m.d.Store.ListMonitors(ctx, s.App)
	if err != nil {
		return nil, err
	}
	d := followDecl{Monitors: []string{}, Labels: labels}
	for _, mo := range ms {
		if mo.On && mo.Filter.Admits(s.Revision, s.Partition, labels[domain.LabelIngress]) {
			d.Monitors = append(d.Monitors, mo.ID)
		}
	}
	if len(d.Monitors) == 0 {
		return nil, nil
	}
	return mustJSON(d), nil
}

// SessionOpening opens the follow of a session the module pinned itself
// on (SessionFollows), at position 0, before the kernel writes it. A pass
// between the two (the service, woken here) finds no session yet and
// keeps the follow; a creation that fails afterwards leaves a follow of no
// session, which a read drops once it is FollowOrphanAge old.
func (m *Module) SessionOpening(ctx context.Context, s module.SessionRef, decl module.Declared) error {
	var d followDecl
	if len(decl) == 0 || string(decl) == "null" || s.Kind == domain.SessionReplay {
		return nil
	}
	if err := json.Unmarshal(decl, &d); err != nil || len(d.Monitors) == 0 {
		return nil
	}
	now := m.d.Clock.Now().UTC()
	f := Follow{Session: s.ID, App: s.App, Revision: s.Revision, Partition: s.Partition, Ingress: d.Labels[domain.LabelIngress],
		Labels: maps0(d.Labels), Monitors: d.Monitors, LastAt: now, CreatedAt: now, UpdatedAt: now}
	if err := m.d.Store.OpenFollow(ctx, f); err != nil {
		return err
	}
	m.KickMonitors()
	return nil
}

func maps0(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// SessionClosed marks the session's follow closed and pulls its due grades
// forward: each due now, nothing waiting on a closed session. The next
// pass reads what is left of it, grades what is due and ends the follow.
func (m *Module) SessionClosed(ctx context.Context, s module.SessionRef) error {
	now := m.d.Clock.Now().UTC()
	found, err := m.d.Store.CloseFollow(ctx, s.ID, now)
	if err != nil || !found {
		return err
	}
	if err := m.pullForward(ctx, s.App, s.ID, now); err != nil {
		return err
	}
	m.KickMonitors()
	return nil
}

// pullForward makes every due grade of the session due at now (at once),
// saying so.
func (m *Module) pullForward(ctx context.Context, app, session string, now time.Time) error {
	xs, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Session: session, Status: MatchDue})
	if err != nil {
		return err
	}
	for _, x := range xs {
		if x.DueAt != nil && !x.DueAt.After(now) {
			continue
		}
		t := now
		x.DueAt = &t
		if x.Trigger.Kind != TriggerAtClose && !strings.Contains(x.Reason, "the session closed") {
			x.Reason += "; the session closed at " + stamp(now)
		}
		if err := m.d.Store.UpdateMatch(ctx, x); err != nil {
			return err
		}
	}
	return nil
}

// SessionDeleted ends the session's follow: an archive or a purge asked
// SessionDrained first, so nothing of it is left to read or grade. It
// removes no grade, match or case, since it fires at an archive too and an
// archived session keeps its grading history; SessionPurged removes those.
func (m *Module) SessionDeleted(ctx context.Context, s module.SessionRef) error {
	m.live.drop(s.ID)
	return m.d.Store.DeleteFollow(ctx, s.ID)
}

// SessionDrained refuses, retryably, while the session's follow is not
// read through or a grade of it is due: an archive or a purge would take
// the rows the reading and the grading read.
func (m *Module) SessionDrained(ctx context.Context, s module.SessionRef) error {
	f, err := m.d.Store.GetFollow(ctx, s.ID)
	if domain.HasCode(err, CodeFollowNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var why []domain.Detail
	if !f.Done {
		why = append(why, domain.Detail{Field: "follow", Code: "unread", Message: fmt.Sprintf("read through position %d, the session's close not read through yet", f.Position)})
	}
	due, err := m.d.Store.ListMatches(ctx, s.App, MatchFilter{Session: s.ID, Status: MatchDue})
	if err != nil {
		return err
	}
	if len(due) > 0 {
		why = append(why, domain.Detail{Field: "due", Code: "due", Message: fmt.Sprintf("%d grades due", len(due))})
	}
	if len(why) == 0 {
		return nil
	}
	return domain.Conflict(CodeUndrained, "the monitors of session "+s.ID+" are not done with it: try again once they are").WithDetails(why...).WithRetryable(true)
}

// ---- the node service ------------------------------------------------------------------------

// liveState is this node's reading of the follows it holds: per session
// the matchers of its monitors' evals, fed to where each got.
type liveState struct {
	mu       sync.Mutex
	sessions map[string]*reading
}

func (l *liveState) get(session string) *reading {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sessions == nil {
		l.sessions = map[string]*reading{}
	}
	r := l.sessions[session]
	if r == nil {
		r = &reading{streams: map[string]*evalStream{}, actors: map[string]match.Actor{}, missed: map[string]bool{}, times: map[int64]time.Time{}}
		l.sessions[session] = r
	}
	return r
}

func (l *liveState) drop(session string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.sessions, session)
}

// reading is one session's matchers and the actors they know.
type reading struct {
	streams map[string]*evalStream // by monitor/eval
	actors  map[string]match.Actor
	missed  map[string]bool     // ids a refresh of the actors did not find, this read
	times   map[int64]time.Time // each row's time, by position: a match ended at its slice's last row
	ctx     context.Context
	load    func(ctx context.Context) ([]domain.Agent, error)
}

// evalStream is one monitor's eval's matcher over the session, fed
// through pos.
type evalStream struct {
	monitor Monitor
	eval    Eval
	s       *match.Stream
	pos     int64
	ended   bool
}

// actor is the session's actor id, read again when the reading does not
// know it (a child spawned since).
func (r *reading) actor(id string) (match.Actor, bool) {
	if a, ok := r.actors[id]; ok {
		return a, true
	}
	if id == "" || r.missed[id] || r.load == nil {
		return match.Actor{}, false
	}
	agents, err := r.load(r.ctx)
	if err == nil {
		for _, a := range agents {
			r.actors[a.ID] = match.Actor{ID: a.ID, Definition: a.Template(), Parent: a.ParentID}
		}
	}
	a, ok := r.actors[id]
	if !ok {
		r.missed[id] = true
	}
	return a, ok
}

// endOf is when slice s ended: its last row's time (or, unread, or), the
// moment a grade of it is taken at.
func (r *reading) endOf(s match.Slice, or time.Time) time.Time {
	if t, ok := r.times[s.To]; ok {
		return t
	}
	return or
}

// KickMonitors wakes the monitors' service (WatchMonitors) at once.
func (m *Module) KickMonitors() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// WatchMonitors is the monitors' node service: a pass at once, then one
// each poll or each wake, until ctx ends. A node without the sessions'
// read follows nothing.
func (m *Module) WatchMonitors(ctx context.Context) {
	if m.d.Sessions == nil {
		return
	}
	for {
		if err := m.PassMonitors(ctx); err != nil && ctx.Err() == nil {
			m.d.Logger.WarnContext(ctx, "quality: a monitors' pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-m.wake:
		case <-m.d.Tick(m.d.Poll):
		}
	}
}

// PassMonitors is one pass of the monitors' service: it leases the
// follows this node may read and reads each from its cursor, recording
// the matches, then leases the due grades whose time has come and settles
// each (sampled, clipped, graded or failed). One pass at a time.
func (m *Module) PassMonitors(ctx context.Context) error {
	if m.d.Sessions == nil {
		return nil
	}
	m.passMu.Lock()
	defer m.passMu.Unlock()
	now := m.d.Clock.Now().UTC()
	fs, err := m.d.Store.ClaimFollows(ctx, m.d.Node, now, now.Add(m.d.LeaseTTL), 0)
	if err != nil {
		return err
	}
	for _, f := range fs {
		if err := m.readFollow(ctx, f); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			m.d.Logger.WarnContext(ctx, "quality: a follow's read failed", "session", f.Session, "err", err)
		}
	}
	return m.settleDue(ctx)
}

// readFollow reads f's session from where its matchers got, recording the
// matches each completes, and saves where it got; a closed session read
// through ends its matchers and the follow.
func (m *Module) readFollow(ctx context.Context, f Follow) error {
	r := m.live.get(f.Session)
	r.ctx, r.missed = ctx, map[string]bool{}
	session := f.Session
	r.load = func(ctx context.Context) ([]domain.Agent, error) { return m.d.Sessions.Actors(ctx, session) }
	if err := m.streamsFor(ctx, f, r); err != nil {
		return err
	}
	from := f.Position
	for _, st := range r.streams {
		from = min(from, st.pos)
	}
	read := false
	for {
		rows, err := m.d.Sessions.Since(ctx, f.Session, from, readBatch)
		if domain.HasCode(err, "not_found.session") {
			// a follow opened before the kernel writes its session: a young
			// one's creation is under way (its next pass reads it), an old
			// one's failed, or its session is gone
			if f.Position == 0 && m.d.Clock.Now().Sub(f.CreatedAt) < FollowOrphanAge {
				return nil
			}
			m.live.drop(f.Session)
			return m.d.Store.DeleteFollow(ctx, f.Session)
		}
		if err != nil {
			return err
		}
		for _, row := range rows {
			r.times[row.Pos] = row.At.UTC()
			if row.Pos > f.Position {
				if row.Step != nil {
					for k, v := range domain.LabelsOf(row.Step.Notes) {
						if f.Labels == nil {
							f.Labels = map[string]string{}
						}
						f.Labels[k] = v
					}
				}
				f.Position, f.LastAt, read = row.Pos, row.At.UTC(), true
			}
			for _, st := range sortedStreams(r) {
				if st.pos >= row.Pos {
					continue
				}
				for _, s := range st.s.Feed(row) {
					if err := m.record(ctx, f, st, s, r.endOf(s, row.At)); err != nil {
						return err
					}
				}
				st.pos = row.Pos
			}
		}
		if len(rows) < readBatch {
			break
		}
		from = rows[len(rows)-1].Pos
	}
	if read {
		if err := m.rearmQuiet(ctx, f); err != nil {
			return err
		}
	}
	if f.Closed {
		at := m.d.Clock.Now().UTC()
		for _, st := range sortedStreams(r) {
			if st.ended {
				continue
			}
			st.ended = true
			for _, s := range st.s.End(true) {
				if err := m.record(ctx, f, st, s, r.endOf(s, at)); err != nil {
					return err
				}
			}
		}
		f.Done = true
	}
	f.UpdatedAt = m.d.Clock.Now().UTC()
	if err := m.d.Store.SaveFollow(ctx, m.d.Node, f); err != nil {
		return err
	}
	if f.Done {
		m.live.drop(f.Session)
	}
	return nil
}

// streamsFor makes sure r has a matcher per eval of every monitor of f
// that is on (its eval's latest version), each new one fed from the
// session's start; a monitor off or gone, or an eval it no longer runs,
// loses its matcher.
func (m *Module) streamsFor(ctx context.Context, f Follow, r *reading) error {
	want := map[string]bool{}
	for _, id := range f.Monitors {
		mo, err := m.d.Store.GetMonitor(ctx, f.App, id)
		if domain.HasCode(err, CodeMonitorNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !mo.On {
			continue
		}
		for _, name := range mo.Evals {
			k := id + "/" + name
			want[k] = true
			if st, ok := r.streams[k]; ok {
				st.monitor = mo
				continue
			}
			e, err := m.d.Store.GetEval(ctx, f.App, name, 0)
			if domain.HasCode(err, CodeEvalNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			r.streams[k] = &evalStream{monitor: mo, eval: e, s: e.Matcher.Stream(r.actor)}
		}
	}
	for k := range r.streams {
		if !want[k] {
			delete(r.streams, k)
		}
	}
	return nil
}

func sortedStreams(r *reading) []*evalStream {
	out := make([]*evalStream, 0, len(r.streams))
	for _, k := range sortedKeys(r.streams) {
		out = append(out, r.streams[k])
	}
	return out
}

// record writes the match of slice s that st's matcher completed, which
// ended at at, when the monitor's labels hold of the session as read: due
// as its trigger says (at once on the match, after a delay since it, once
// quiet, at the close; at once when the session has closed), counted.
func (m *Module) record(ctx context.Context, f Follow, st *evalStream, s match.Slice, at time.Time) error {
	mo := st.monitor
	if !mo.Filter.LabelsHold(f.Labels) {
		return nil
	}
	at = at.UTC()
	x := Match{App: f.App, Monitor: mo.ID, Eval: st.eval.Name, Version: st.eval.Version, Session: f.Session, Partition: f.Partition, Revision: f.Revision,
		Ingress: f.Ingress, Slice: s, MatchedAt: at, Trigger: mo.Trigger, Status: MatchDue}
	d := mo.Trigger.Duration.D()
	switch mo.Trigger.Kind {
	case TriggerAfter:
		due := at.Add(d)
		x.DueAt, x.Reason = &due, fmt.Sprintf("after %s since the match at %s", shortDuration(d), stamp(at))
	case TriggerQuiet:
		due := f.LastAt.Add(d)
		x.DueAt, x.Reason = &due, "quiet since "+stamp(f.LastAt)
	case TriggerAtClose:
		x.Reason = "at close"
	default:
		now := m.d.Clock.Now().UTC()
		x.DueAt, x.Reason = &now, "on match"
	}
	if f.Closed && mo.Trigger.Delayed() {
		now := m.d.Clock.Now().UTC()
		x.DueAt = &now
		if mo.Trigger.Kind != TriggerAtClose {
			x.Reason += "; the session closed"
		}
	}
	added, err := m.d.Store.AddMatch(ctx, x)
	if err != nil || !added {
		return err
	}
	c := Counts{Matched: 1}
	if mo.Trigger.Delayed() {
		c.Due = 1
	}
	return m.d.Store.AddCounts(ctx, f.App, mo.ID, at, c)
}

// rearmQuiet moves the session's quiet due grades to the quiet span past
// its newest row: quiet re-arms on each step.
func (m *Module) rearmQuiet(ctx context.Context, f Follow) error {
	xs, err := m.d.Store.ListMatches(ctx, f.App, MatchFilter{Session: f.Session, Status: MatchDue})
	if err != nil {
		return err
	}
	for _, x := range xs {
		if x.Trigger.Kind != TriggerQuiet || x.DueAt == nil {
			continue
		}
		due := f.LastAt.Add(x.Trigger.Duration.D())
		if !due.After(*x.DueAt) {
			continue
		}
		x.DueAt, x.Reason = &due, "quiet since "+stamp(f.LastAt)
		if err := m.d.Store.UpdateMatch(ctx, x); err != nil {
			return err
		}
	}
	return nil
}

// settleDue leases the due grades whose time has come and settles each.
func (m *Module) settleDue(ctx context.Context) error {
	now := m.d.Clock.Now().UTC()
	xs, err := m.d.Store.ClaimDue(ctx, m.d.Node, now, now.Add(m.d.LeaseTTL), dueBatch)
	if err != nil {
		return err
	}
	for _, x := range xs {
		if err := m.settle(ctx, x); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			m.d.Logger.WarnContext(ctx, "quality: a due grade did not settle", "session", x.Session, "eval", x.Eval, "monitor", x.Monitor, "err", err)
		}
	}
	return nil
}

// settle decides a due grade: dropped when its monitor is gone or off;
// sampled out by the rate; clipped by the hourly ceiling; else graded (its
// source the monitor), or tried again later when the grade could not be
// taken (failed after MaxGradeAttempts).
func (m *Module) settle(ctx context.Context, x Match) error {
	now := m.d.Clock.Now().UTC()
	decide := func(status string, c Counts) error {
		x.Status, x.DecidedAt, x.Owner, x.LeaseUntil = status, &now, "", time.Time{}
		if err := m.d.Store.UpdateMatch(ctx, x); err != nil {
			return err
		}
		if c == (Counts{}) {
			return nil
		}
		return m.d.Store.AddCounts(ctx, x.App, x.Monitor, now, c)
	}
	mo, err := m.d.Store.GetMonitor(ctx, x.App, x.Monitor)
	switch {
	case domain.HasCode(err, CodeMonitorNotFound):
		x.Error = "the monitor is gone"
		return decide(MatchDropped, Counts{})
	case err != nil:
		return err
	case !mo.On:
		x.Error = "the monitor is off"
		return decide(MatchDropped, Counts{})
	}
	if !sampled(x, mo.Sample.Rate) {
		return decide(MatchSampledOut, Counts{SampledOut: 1})
	}
	if mo.Sample.Ceiling > 0 {
		n, err := m.gradedThisHour(ctx, x.App, x.Monitor, now)
		if err != nil {
			return err
		}
		if n >= mo.Sample.Ceiling {
			return decide(MatchClipped, Counts{Clipped: 1})
		}
	}
	g, err := m.gradeMatch(ctx, x)
	if err != nil {
		x.Attempts++
		x.Error = errText(err)
		if x.Attempts >= MaxGradeAttempts {
			return decide(MatchFailed, Counts{})
		}
		next := now.Add(gradeBackoff)
		x.DueAt, x.Owner, x.LeaseUntil = &next, "", time.Time{}
		return m.d.Store.UpdateMatch(ctx, x)
	}
	if g == nil {
		x.Error = "the moment no longer matches the eval's version"
		return decide(MatchFailed, Counts{})
	}
	x.Value, x.CostMicros, x.Error = g.Value, g.CostMicros, g.Error
	return decide(MatchGraded, Counts{})
}

// ceilingSpan bounds how far back the ceiling looks for a match graded in
// the current hour: a match is graded within this long of its moment.
const ceilingSpan = 30 * 24 * time.Hour

// gradedThisHour is how many of app's monitor's matches were graded in the
// clock hour now is in (the ceiling's count).
func (m *Module) gradedThisHour(ctx context.Context, app, monitor string, now time.Time) (int, error) {
	hour := now.Truncate(time.Hour)
	xs, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Monitor: monitor, Status: MatchGraded, Since: hour.Add(-ceilingSpan)})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range xs {
		if x.DecidedAt != nil && !x.DecidedAt.Before(hour) {
			n++
		}
	}
	return n, nil
}

// gradeMatch grades the match's moment by its eval's version, the session
// read as it stands now (live, or from its archive file): the grade of
// the slice starting where the match's did (nil when the matcher no
// longer finds one there).
func (m *Module) gradeMatch(ctx context.Context, x Match) (*Grade, error) {
	if m.d.Host == nil {
		return nil, noHost()
	}
	e, err := m.d.Store.GetEval(ctx, x.App, x.Eval, x.Version)
	if err != nil {
		return nil, err
	}
	rd, err := m.d.Host.Snapshot(ctx, x.Session)
	if err != nil {
		return nil, err
	}
	gs, err := m.grade(ctx, e, rd, gradeScope{at: x.Slice.From, source: GradeSource{Kind: SourceMonitor, Monitor: x.Monitor}})
	if err != nil || len(gs) == 0 {
		return nil, err
	}
	return &gs[0], nil
}

// sampled says the rate takes the match: a draw from its key (so the same
// match is always taken or always not, on any node), under the rate.
func sampled(x Match, rate float64) bool {
	switch {
	case rate >= 1:
		return true
	case rate <= 0:
		return false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(x.App + "\x00" + x.Key()))
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], h.Sum64())
	return float64(binary.BigEndian.Uint64(b[:])>>11)/float64(1<<53) < rate
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// ListDue is app's monitor's due grades, soonest due first (at close
// last).
func (m *Module) ListDue(ctx context.Context, app, monitor string) ([]Match, error) {
	if _, err := m.d.Store.GetMonitor(ctx, app, monitor); err != nil {
		return nil, err
	}
	xs, err := m.d.Store.ListMatches(ctx, app, MatchFilter{Monitor: monitor, Status: MatchDue})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(xs, func(a, b Match) int {
		switch {
		case a.DueAt == nil && b.DueAt == nil:
			return strings.Compare(a.Key(), b.Key())
		case a.DueAt == nil:
			return 1
		case b.DueAt == nil:
			return -1
		case !a.DueAt.Equal(*b.DueAt):
			return a.DueAt.Compare(*b.DueAt)
		}
		return strings.Compare(a.Key(), b.Key())
	})
	return xs, nil
}

// ListMonitorMatches is app's monitor's matches of a status ("" any),
// newest first.
func (m *Module) ListMonitorMatches(ctx context.Context, app, monitor, status string) ([]Match, error) {
	if _, err := m.d.Store.GetMonitor(ctx, app, monitor); err != nil {
		return nil, err
	}
	return m.d.Store.ListMatches(ctx, app, MatchFilter{Monitor: monitor, Status: status})
}
