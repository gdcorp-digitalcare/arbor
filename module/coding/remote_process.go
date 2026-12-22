package coding

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
)

// The processes of a workspace on a host (docs/2026-12-15-design-remote-workspaces.md
// §3). A host's daemon never calls the node, so what a local engine does by a
// wake (a process ended, a line matched, a port opened) the node does by
// asking: PollProcesses reads the process table of each workspace that has
// something to be told of, judges the agents' held waits as a notice would
// (host.Waits.Ready), and posts the workspace actor the same process notice a
// local engine's wake posts. The notice's own step then answers the waits from
// the processes as they are, exactly as it does for a local workspace, so the
// actor and the agent see no difference.
//
// Which workspaces: those with a held wait (found in the module's store, so a
// node that restarts, or a node that never saw the wait, finds it) and those
// this node last saw with a running process (in memory). A workspace with none
// of either costs nothing. How often: a workspace is read every
// Deps.ProcessPollEvery, less often by doubling up to MaxProcessPollEvery as
// nothing changes, and at once again when something does. Each host is read
// under its own bounded context and its own lease (Store.Attend, the lease the
// host's sweep takes), a host that does not answer delays no other, and a node
// that dies is replaced by another within one lease.

const (
	// DefaultProcessPollEvery is how often the node reads the processes of a
	// workspace on a host that has a held wait or a running process it watches
	// (Deps.ProcessPollEvery overrides it: a node flag at turn-on, never a
	// setting an app can choose). Two seconds is a person's patience with a
	// command that is about to answer; the cost is one list of processes
	// (and one read of the new output for an output wait) a host every two
	// seconds while someone waits.
	DefaultProcessPollEvery = 2 * time.Second
	// MaxProcessPollEvery is the interval a workspace is read at once nothing
	// has changed for several reads: the interval doubles from the base to
	// this, and falls back to the base when a process moves.
	MaxProcessPollEvery = 15 * time.Second
	// pollReadTimeout bounds one read of a host's processes; the host's lease is
	// held across it, so it is shorter than the step's bound and than the lease.
	pollReadTimeout = 8 * time.Second
	// failedPollMax is the ceiling of the interval at which a host that does not
	// answer is read.
	failedPollMax = time.Minute
	// pollConcurrency is how many hosts are being read at once.
	pollConcurrency = 16
	// farFuture reads every wait of the store through DueWaits.
	farFuture = 50 * 365 * 24 * time.Hour
)

// PollHolder is the name under which a node's poll holds a row's lease: not the
// node's own, which the host's sweep holds it under, so the two passes of one
// node keep each other off the row, and a Release by one never frees the
// other's hold.
func PollHolder(node string) string { return node + "#poll" }

// pollState is what a node keeps of one workspace it polls: when it is next
// read, how far apart the reads are now, the signature of the processes the
// actor was last shown or told of (known: it is one), and whether its last read
// failed (a failure is warned of once, until a read succeeds).
type pollState struct {
	next    time.Time
	every   time.Duration
	sig     string
	known   bool
	failing bool
}

// processKeep is what the module keeps in memory of the processes of the
// workspaces on hosts. Nothing here is the only copy of a fact: a restart, or
// another node, finds the waits in the store, the running processes by reading
// the hosts, and the output again from its start, which gives the same answer.
type processKeep struct {
	mu       sync.Mutex
	polls    map[string]*pollState
	watching map[string]bool
	inflight map[string]bool
	locals   map[string]time.Time
	cursors  map[string]waitCursor
	watches  map[string]string
	tables   map[string][]engine.ProcessView
	ended    map[string][]engine.ProcessView
	scanAt   time.Time
}

// waitCursor is how far into a process's output a wait has looked: the byte
// after the last whole line that was read without a match.
type waitCursor struct {
	actor string
	at    int64
}

func newProcessKeep() *processKeep {
	return &processKeep{polls: map[string]*pollState{}, watching: map[string]bool{}, inflight: map[string]bool{}, locals: map[string]time.Time{},
		cursors: map[string]waitCursor{}, watches: map[string]string{}, tables: map[string][]engine.ProcessView{}, ended: map[string][]engine.ProcessView{}}
}

func (k *processKeep) pollOf(actor string, base time.Duration) *pollState {
	st := k.polls[actor]
	if st == nil {
		st = &pollState{every: base}
		k.polls[actor] = st
	}
	return st
}

func watchKey(actor, process, name string) string { return actor + "\x00" + process + "\x00" + name }

// forget drops what is kept of a workspace.
func (k *processKeep) forget(actor string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.polls, actor)
	delete(k.watching, actor)
	delete(k.tables, actor)
	delete(k.ended, actor)
	prefix := actor + "\x00"
	for key := range k.watches {
		if strings.HasPrefix(key, prefix) {
			delete(k.watches, key)
		}
	}
	for id, c := range k.cursors {
		if c.actor == actor {
			delete(k.cursors, id)
		}
	}
}

// watch puts a workspace on the list of those to read, and when promptly: a
// wait that was just held is read within the base interval, not at the end of a
// backoff.
func (m *Module) watch(actor string, promptly bool) {
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	m.procs.watching[actor] = true
	if st := m.procs.polls[actor]; promptly && st != nil {
		st.every = m.d.ProcessPollEvery
		if next := m.d.Clock.Now().Add(st.every); st.next.After(next) {
			st.next = next
		}
	}
}

// seedWatching puts every open workspace on a host on the list of those to
// read once: a node that starts finds the processes that run on them and watches
// those, so the notice of a process's end that a local engine's wake would give
// still comes after a restart. A workspace with nothing running and no wait is
// dropped by its first read.
func (m *Module) seedWatching(ctx context.Context) {
	rows, err := m.d.Store.Hosts(ctx, []HostState{HostOpen}, m.d.Node, m.d.Clock.Now().Add(farFuture), 0)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the workspaces on hosts could not be read to find their processes", slog.Any("error", err))
		return
	}
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	for _, w := range rows {
		if w.State == StateOpen {
			m.procs.watching[w.Actor] = true
		}
	}
}

// PollProcesses is one pass over the workspaces on hosts that are due a read,
// and waits for those reads: the tick of Run starts them and does not wait (see
// startPolls). A failed read is logged and its workspace read again after its
// backoff; the pass fails only when it could not look for what to read.
func (m *Module) PollProcesses(ctx context.Context) error {
	wait, err := m.startPolls(ctx)
	wait()
	return err
}

// startPolls starts, each on its own goroutine, bounded context and lease, the
// read of every workspace that is due and not being read, and returns at once:
// wait blocks until the reads it started are done. A host that hangs is skipped
// by the ticks that follow while its read lasts, and delays no other host.
func (m *Module) startPolls(ctx context.Context) (wait func(), err error) {
	none := func() {}
	if len(m.d.Provisioners) == 0 || m.d.Post == nil || m.d.Dial == nil {
		return none, nil
	}
	now := m.d.Clock.Now()
	m.procs.mu.Lock()
	scan := !now.Before(m.procs.scanAt)
	if scan {
		m.procs.scanAt = now.Add(m.d.ProcessPollEvery)
	}
	m.procs.mu.Unlock()
	if scan {
		// the waits other nodes (or an earlier run of this one) hold: found in the
		// store, at most once an interval
		waits, err := m.d.Store.DueWaits(ctx, now.Add(farFuture))
		if err != nil {
			return none, err
		}
		m.procs.mu.Lock()
		for _, wt := range waits {
			if until, local := m.procs.locals[wt.Actor]; !local || !now.Before(until) {
				m.procs.watching[wt.Actor] = true
			}
		}
		m.procs.mu.Unlock()
	}
	// the hosts that are due and not being read, oldest due first; each is
	// marked as read before the next is counted, so no more than pollConcurrency
	// are being read at once, and the rest wait for a later tick
	type dueHost struct {
		actor string
		at    time.Time
	}
	var candidates []dueHost
	m.procs.mu.Lock()
	for a := range m.procs.watching {
		if m.procs.inflight[a] {
			continue
		}
		if st := m.procs.polls[a]; st == nil {
			candidates = append(candidates, dueHost{a, time.Time{}})
		} else if !now.Before(st.next) {
			candidates = append(candidates, dueHost{a, st.next})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].at.Equal(candidates[j].at) {
			return candidates[i].at.Before(candidates[j].at)
		}
		return candidates[i].actor < candidates[j].actor
	})
	var due []string
	for _, c := range candidates {
		if len(m.procs.inflight) >= pollConcurrency {
			break
		}
		m.procs.inflight[c.actor] = true
		due = append(due, c.actor)
	}
	m.procs.mu.Unlock()

	var wg sync.WaitGroup
	for _, a := range due {
		wg.Add(1)
		m.sweeps.Add(1)
		go func() {
			defer wg.Done()
			defer m.sweeps.Done()
			step, cancel := context.WithTimeout(ctx, hostStepTimeout)
			err := m.pollHost(step, a)
			cancel()
			m.procs.mu.Lock()
			delete(m.procs.inflight, a)
			st := m.procs.polls[a]
			first := err != nil && st != nil && !st.failing
			if st != nil {
				st.failing = err != nil
			}
			m.procs.mu.Unlock()
			switch {
			case err == nil || ctx.Err() != nil:
			case first:
				m.d.Logger.WarnContext(ctx, "coding: a workspace's processes could not be read", slog.String("workspace", a), slog.Any("error", err))
			default:
				m.d.Logger.DebugContext(ctx, "coding: a workspace's processes could not be read again", slog.String("workspace", a), slog.Any("error", err))
			}
		}()
	}
	return wg.Wait, nil
}

// pollTick is Run's tick of the poll.
func (m *Module) pollTick(ctx context.Context) {
	if _, err := m.startPolls(ctx); err != nil && ctx.Err() == nil {
		m.d.Logger.WarnContext(ctx, "coding: the processes' pass failed", slog.Any("error", err))
	}
}

// How a read ends, for when the workspace is read next.
const (
	readChanged = iota // something moved or was told: soon
	readQuiet          // nothing new: later, up to the ceiling
	readFailed         // the host did not answer: not before a read could have ended
)

// backoff says when actor is read next, counted from the clock now (after the
// read, which may have taken as long as its bound): the base interval after a
// read that found something, doubled up to the ceiling after one that found
// nothing, and after a failure not sooner than twice a read's bound, doubling up
// to a minute, so a host that does not answer is not asked again at once and its
// lease is free in between.
func (m *Module) backoff(actor string, how int) {
	base := m.d.ProcessPollEvery
	now := m.d.Clock.Now()
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	st := m.procs.pollOf(actor, base)
	switch how {
	case readChanged:
		st.every = base
	case readQuiet:
		st.every = min(max(st.every*2, base), max(MaxProcessPollEvery, base))
	default:
		st.every = min(max(st.every*2, 2*pollReadTimeout), failedPollMax)
	}
	st.next = now.Add(st.every)
}

// pollHost reads one workspace's host under the lease and tells the actor what
// it finds.
func (m *Module) pollHost(ctx context.Context, actor string) error {
	w, err := m.d.Store.Get(ctx, actor)
	if domain.HasCode(err, CodeWorkspaceNotFound) {
		m.procs.forget(actor)
		return nil
	}
	if err != nil {
		m.backoff(actor, readFailed)
		return err
	}
	now := m.d.Clock.Now()
	if !w.Host.Remote() {
		// a local workspace's waits are its engine's: not looked at again for a while
		m.procs.mu.Lock()
		m.procs.locals[actor] = now.Add(4 * MaxProcessPollEvery)
		delete(m.procs.watching, actor)
		delete(m.procs.polls, actor)
		m.procs.mu.Unlock()
		return nil
	}
	holder := PollHolder(m.d.Node)
	held, err := m.d.Store.Attend(ctx, actor, holder, now, now.Add(hostLease))
	if err != nil {
		m.backoff(actor, readFailed)
		return err
	}
	if !held {
		m.backoff(actor, readChanged)
		return nil
	}
	defer func() { _ = m.d.Store.Release(context.WithoutCancel(ctx), actor, holder) }()
	// the row as it is under the lease
	if w, err = m.d.Store.Get(ctx, actor); err != nil {
		m.backoff(actor, readFailed)
		return err
	}
	switch w.Host.State {
	case HostOpen:
	case HostLost, HostStopped, HostClosed:
		return m.hostEnded(ctx, w)
	default:
		m.backoff(actor, readQuiet)
		return nil // not open yet: no process, no wait
	}
	if w.State != StateOpen {
		m.backoff(actor, readQuiet)
		return nil // a closed workspace's waits were answered by its close
	}
	// the read is bounded tighter than the step: the lease is held across it
	read, cancel := context.WithTimeout(ctx, pollReadTimeout)
	rd, err := m.w.Ready(read, m.hostedRunner(m.placeOf(w), w), actor)
	cancel()
	if err != nil {
		m.backoff(actor, readFailed)
		return err
	}
	m.pruneCursors(actor, rd.Waits)

	m.procs.mu.Lock()
	st := m.procs.pollOf(actor, m.d.ProcessPollEvery)
	changed := st.known && st.sig != rd.Signature
	m.procs.mu.Unlock()
	answerable := len(rd.Answerable) > 0
	if answerable || changed {
		// one id for what is told: a post made again (by this node after a lost
		// reply, by another that read the same) lands once. The minute makes
		// another telling of it another message: a wait that is still answerable
		// a minute later was not answered by the notice (its step failed, its
		// answer was lost), and a table that returns to a signature it had (a port
		// opened, closed, opened again) is told afresh.
		ids := append([]string(nil), rd.Answerable...)
		sort.Strings(ids)
		id := processNoticeID(actor, rd.Signature, strings.Join(ids, ","), strconv.FormatInt(m.d.Clock.Now().Unix()/60, 10))
		if err := m.postNotice(ctx, w, id); err != nil {
			m.backoff(actor, readChanged)
			return err
		}
	}
	m.procs.mu.Lock()
	// what the actor knows is now this table; a first read says nothing of what
	// it finds (a node that has just started does not know what the actor was shown)
	st.sig, st.known = rd.Signature, true
	if !rd.Running && len(rd.Waits) == 0 {
		// nothing runs and nobody waits: nothing more to read until a process
		// is started again
		delete(m.procs.watching, actor)
		delete(m.procs.polls, actor)
		m.procs.mu.Unlock()
		return nil
	}
	m.procs.mu.Unlock()
	if answerable || changed {
		m.backoff(actor, readChanged)
	} else {
		m.backoff(actor, readQuiet)
	}
	return nil
}

// hostEnded answers the held waits of a workspace whose host is lost, stopped
// or gone. A lost host wins over a deadline: when the host is known lost at the
// time a wait is judged, the answer is that its process was lost, whether or not
// the wait's deadline has passed too, as a local workspace whose engine died
// answers (waitResult reads a process that is no longer running before it reads
// the deadline). The deadline's own notice finds the host not open and answers
// nothing; this pass answers. Its processes are lost with the host, as a local
// engine's are when the node that ran them restarts, and the agent is told the
// host's own reason.
func (m *Module) hostEnded(ctx context.Context, w Workspace) error {
	waits, err := m.d.Store.ListWaits(ctx, w.Actor)
	if err != nil {
		return err
	}
	if len(waits) == 0 {
		m.procs.forget(w.Actor)
		return nil
	}
	reason := "the workspace's host is gone"
	switch w.Host.State {
	case HostLost:
		reason = "the workspace's host was lost" + hostWhy(w)
	case HostStopped:
		reason = "the workspace's host is stopped"
	}
	answers, err := m.w.Ended(ctx, w.Actor, func(context.Context) ([]engine.ProcessView, error) {
		views := make([]engine.ProcessView, 0, len(waits))
		for _, wt := range waits {
			views = append(views, engine.ProcessView{ID: wt.Process, State: engine.ProcessLost, Reason: reason})
		}
		return views, nil
	})
	if err != nil {
		return err
	}
	m.answerEnded(ctx, w, answers)
	m.procs.forget(w.Actor)
	return nil
}

// processNoticeID is the id a process notice is posted under: the workspace and a
// digest of what the notice tells, so the same telling is the same message.
func processNoticeID(actor string, parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "process-notice:" + actor + ":" + hex.EncodeToString(sum[:8])
}

// postNotice posts the workspace actor a process notice under id (a poster that
// takes one lands it once).
func (m *Module) postNotice(ctx context.Context, w Workspace, id string) error {
	raw := mustJSON(map[string]any{"kind": host.NoticeKind, "notice": id})
	if p, ok := m.d.Post.(IdentifiedPoster); ok {
		_, _, err := p.PostAs(ctx, refOf(w), w.Actor, id, raw)
		return err
	}
	_, _, err := m.d.Post.Post(ctx, refOf(w), w.Actor, raw)
	return err
}

// postDue is the watcher's post of a notice for a wait past its deadline: for a
// workspace on a host it carries an id made of the waits that are due, so that
// the nodes that each find them due land one message.
func (m *Module) postDue(ctx context.Context, s host.SessionRef, actor string) error {
	w, err := m.d.Store.Get(ctx, actor)
	if err != nil || !w.Host.Remote() {
		return m.post(ctx, s, actor)
	}
	due, err := m.w.Due(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, wt := range due {
		if wt.Actor == actor {
			ids = append(ids, wt.ID)
		}
	}
	sort.Strings(ids)
	return m.postNotice(ctx, w, processNoticeID(actor, "due", strings.Join(ids, ",")))
}

// ---- reading a wait's output ----------------------------------------------------------------------

// hostedRunner is a workspace on a host as the waits see it: its place's
// operations, and the reading of an output wait the daemon cannot do (it
// installs a watch only when a command starts).
type hostedRunner struct {
	placeRunner
	m *Module
}

func (m *Module) hostedRunner(p place, w Workspace) host.Runner {
	return hostedRunner{placeRunner: placeRunner{p: p, w: w}, m: m}
}

var _ host.Checker = hostedRunner{}

// CheckOutput looks, once, for the wait's pattern in the process's output from
// where the last look ended: the pattern holds when the output has a whole
// line that matches, the first such line since the process began, as a local
// engine's wait reads it. A look that finds nothing remembers where it ended; a
// node that has not looked (a restart, another node) starts from the first byte
// the host kept, which finds the same line. A look that finds one remembers
// nothing, so the notice's own look finds it again.
func (r hostedRunner) CheckOutput(ctx context.Context, wt host.Wait) (string, bool, error) {
	c, err := r.m.clientOf(ctx, r.w)
	if err != nil {
		return "", false, err
	}
	r.m.procs.mu.Lock()
	from := r.m.procs.cursors[wt.ID].at
	r.m.procs.mu.Unlock()
	chk, err := c.CheckOutput(ctx, wt.Process, wt.Pattern, from)
	if err != nil {
		return "", false, err
	}
	if chk.Matched {
		return chk.Line, true, nil
	}
	r.m.procs.mu.Lock()
	r.m.procs.cursors[wt.ID] = waitCursor{actor: wt.Actor, at: chk.Cursor}
	r.m.procs.mu.Unlock()
	return "", false, nil
}

// pruneCursors forgets the cursors of the actor's waits that are gone.
func (m *Module) pruneCursors(actor string, waits []host.Wait) {
	keep := map[string]bool{}
	for _, wt := range waits {
		keep[wt.ID] = true
	}
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	for id, c := range m.procs.cursors {
		if c.actor == actor && !keep[id] {
			delete(m.procs.cursors, id)
		}
	}
}

// ---- what the node notes of a process's start ---------------------------------------------------------

// noteReply is what the module takes from a reply of the shell or the process
// operation on a host: the processes it shows the actor (their signature is what
// the actor knows, so a poll tells it only what moved since), and that one runs
// (the workspace is then watched). A shell's watches are remembered by their
// names, which a daemon knows only for the command's own life: a wait by a
// watch's name is a wait for its pattern.
func (m *Module) noteReply(w Workspace, op string, args json.RawMessage, r engine.Reply) {
	if !w.Host.Remote() || r.Error != nil {
		return
	}
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	if procs := r.State.Processes; len(procs) > 0 {
		st := m.procs.pollOf(w.Actor, m.d.ProcessPollEvery)
		st.sig, st.known = host.Signature(procs), true
	}
	running := false
	for _, p := range r.State.Processes {
		running = running || p.State == engine.ProcessRunning
	}
	if r.Fact != nil && r.Fact.Kind == engine.FactProcess {
		var body struct {
			Processes []engine.ProcessView `json:"processes"`
		}
		if json.Unmarshal(r.Fact.Body, &body) == nil {
			for _, p := range body.Processes {
				running = running || p.State == engine.ProcessRunning
			}
		}
	}
	if running {
		m.procs.watching[w.Actor] = true
	}
	if op != engine.OpShell {
		return
	}
	var a struct {
		Watch []struct {
			Name    string `json:"name"`
			Pattern string `json:"pattern"`
		} `json:"watch"`
	}
	var res struct {
		Process string `json:"process"`
	}
	if json.Unmarshal(args, &a) == nil && json.Unmarshal(r.Result, &res) == nil && res.Process != "" {
		for _, wt := range a.Watch {
			m.procs.watches[watchKey(w.Actor, res.Process, wt.Name)] = wt.Pattern
		}
	}
}

// byWatchName turns a wait or a watch by a watch's name into one by its pattern,
// for a workspace on a host: the daemon installs a watch only when a command
// starts, so a name means what the command was started with. A name this node
// did not see started (it restarted since, or another node started the
// command) is refused with the way out: the wait's pattern.
func (m *Module) byWatchName(w Workspace, args json.RawMessage) (json.RawMessage, error) {
	var a map[string]any
	if json.Unmarshal(args, &a) != nil {
		return args, nil
	}
	name, _ := a["name"].(string)
	action, _ := a["action"].(string)
	if name == "" || (action != engine.ActionWait && action != engine.ActionWatch) {
		return args, nil
	}
	if p, _ := a["pattern"].(string); p != "" {
		if action == engine.ActionWatch {
			// a watch added to a running process by name: waited on by that name
			id, _ := a["id"].(string)
			m.procs.mu.Lock()
			m.procs.watches[watchKey(w.Actor, id, name)] = p
			m.procs.mu.Unlock()
		}
		delete(a, "name")
		return mustJSON(a), nil
	}
	id, _ := a["id"].(string)
	m.procs.mu.Lock()
	pattern, ok := m.procs.watches[watchKey(w.Actor, id, name)]
	m.procs.mu.Unlock()
	if !ok {
		return nil, domain.New(engine.CodeWatchNotFound, "this node does not know a watch named "+name+" of process "+id+
			": on a workspace on a host a watch's name is known only to the node that started the command. Wait until output with the watch's pattern instead (ws_process action=\"wait\" until=\"output\" pattern=...)").WithRetryable(false)
	}
	a["pattern"] = pattern
	delete(a, "name")
	return mustJSON(a), nil
}

// ---- the end of a workspace on a host ----------------------------------------------------------------------------

// finalTable keeps, before a workspace's host is destroyed, the processes it
// had as a local engine's close leaves them: the running ones killed. It is what
// the held waits are answered from. A host that cannot be read is answered from
// the last table this node read, and without one the waits are answered as
// timed out by the close.
func (m *Module) finalTable(ctx context.Context, p remotePlace, w Workspace) {
	var vs []engine.ProcessView
	if w.Host.State == HostOpen {
		step, cancel := context.WithTimeout(ctx, hostStepTimeout)
		got, err := p.ProcessTable(step, w)
		cancel()
		if err == nil {
			vs = got
		}
	}
	m.procs.mu.Lock()
	defer m.procs.mu.Unlock()
	if vs == nil {
		vs = m.procs.tables[w.Actor]
	}
	out := make([]engine.ProcessView, 0, len(vs))
	for _, v := range vs {
		if v.State == engine.ProcessRunning {
			v.State, v.Reason, v.Ports = engine.ProcessKilled, "the workspace was closed", nil
		}
		out = append(out, v)
	}
	m.procs.ended[w.Actor] = out
}

// noteTable remembers the last table read of a workspace.
func (m *Module) noteTable(actor string, vs []engine.ProcessView) {
	m.procs.mu.Lock()
	m.procs.tables[actor] = vs
	m.procs.mu.Unlock()
}

// takeEnded is the table finalTable kept, and lets go of everything the node
// kept of the workspace.
func (m *Module) takeEnded(actor string) []engine.ProcessView {
	m.procs.mu.Lock()
	vs := m.procs.ended[actor]
	m.procs.mu.Unlock()
	m.procs.forget(actor)
	return vs
}
