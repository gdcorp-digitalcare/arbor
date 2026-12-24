package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/files"
	"github.com/loaapp/workspace/engine/gitws"
	statefiles "github.com/loaapp/workspace/engine/state/files"
)

// The live engines: one engine is one workspace's (its tree, its state
// directory, its processes), constructed on demand from the workspace's row
// and kept while the workspace is in use. It is closed and let go at the
// workspace's close, at the node's stop (the row left open: a node that
// starts again brings it back if its state records a running process or a
// held wait waits on it), and when its row is found closed.

// slot is one workspace's place in the map of live engines. mu is held
// while the engine is constructed, so two first calls construct one; e is
// read under it.
type slot struct {
	// open makes the opens of one actor one at a time: an open that meets a
	// tree with no row removes it, which must never be another open's.
	open sync.Mutex
	mu   sync.Mutex
	e    *engine.Engine
	// gone says the workspace ended: nothing is constructed for it again.
	gone bool
}

func (s *slot) engine() *engine.Engine {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.e
}

func (m *Module) slotOf(actor string) *slot {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.live[actor]
	if !ok {
		s = &slot{}
		m.live[actor] = s
	}
	return s
}

// localCheckpoint is the engine's checkpoint of w, constructed when none is
// live.
func (m *Module) localCheckpoint(ctx context.Context, w Workspace, reason string) (json.RawMessage, error) {
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return nil, err
	}
	return e.Checkpoint(ctx, reason)
}

// localKept are w's processes as its state keeps them, under the lock that
// guards its engine's construction (what a close left, for the answers of
// the calls held on them).
func (m *Module) localKept(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	sl := m.slotOf(w.Actor)
	sl.mu.Lock()
	defer sl.mu.Unlock()
	return m.keptProcesses(ctx, w)
}

// localWatch is one pass of the live engines' watch (their ports, their
// quota, the wake they owe), in the order of their actors.
func (m *Module) localWatch(ctx context.Context) error {
	var first error
	for _, l := range m.liveEngines() {
		if err := l.e.Watch(ctx); err != nil {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's watch failed", slog.String("workspace", l.actor), slog.Any("error", err))
			if first == nil {
				first = err
			}
		}
	}
	return first
}

// localStop closes every engine live, the rows left as they are.
func (m *Module) localStop(ctx context.Context, reason string) {
	m.mu.Lock()
	actors := make([]string, 0, len(m.live))
	for a := range m.live {
		actors = append(actors, a)
	}
	m.mu.Unlock()
	for _, a := range actors {
		m.closeEngine(ctx, a, reason, false)
	}
}

// localPushPlan is pushPlan on this node's engine.
func (m *Module) localPushPlan(ctx context.Context, w Workspace) (engine.PushPlan, error) {
	if w.Branch == "" {
		return engine.PushPlan{}, domain.Invalid("the workspace has no branch of its own")
	}
	if w.Node != "" && m.d.Node != "" && w.Node != m.d.Node {
		return engine.PushPlan{}, domain.Unavailable("the workspace's tree is on node "+w.Node+", not this one", nil)
	}
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return engine.PushPlan{}, err
	}
	return e.PushPlan(ctx)
}

// localDo performs op of w on its engine, constructed when none is live.
func (m *Module) localDo(ctx context.Context, w Workspace, call engine.Call, op string, args json.RawMessage) (engine.Reply, error) {
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return engine.Reply{}, err
	}
	return e.Do(ctx, call, op, args)
}

// localStanding is the engine's word of where w stands.
func (m *Module) localStanding(ctx context.Context, w Workspace) (engine.Standing, error) {
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return engine.Standing{}, err
	}
	return e.Standing(ctx)
}

// localProcessTable is the engine's own process table, constructed when none
// is live: a closed engine is the error engine.CodeClosed.
func (m *Module) localProcessTable(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return nil, err
	}
	return e.Processes(ctx)
}

// localEvents is the engine's events after from.
func (m *Module) localEvents(ctx context.Context, w Workspace, from engine.Cursor, limit int) (engine.EventRead, error) {
	e, err := m.engineFor(ctx, w)
	if err != nil {
		return engine.EventRead{}, err
	}
	return e.EventsAfter(ctx, from, limit)
}

// liveEngine is an engine in the map and its actor.
type liveEngine struct {
	actor string
	e     *engine.Engine
}

// liveEngines are the engines live now, by actor.
func (m *Module) liveEngines() []liveEngine {
	m.mu.Lock()
	slots := make(map[string]*slot, len(m.live))
	for a, s := range m.live {
		slots[a] = s
	}
	m.mu.Unlock()
	out := make([]liveEngine, 0, len(slots))
	for a, s := range slots {
		if e := s.engine(); e != nil {
			out = append(out, liveEngine{actor: a, e: e})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].actor < out[j].actor })
	return out
}

// engineFor is the engine of w, an open row, constructed when none is live.
func (m *Module) engineFor(ctx context.Context, w Workspace) (*engine.Engine, error) {
	if w.State != StateOpen {
		return nil, closedRefusal(w.State)
	}
	s := m.slotOf(w.Actor)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.e != nil {
		return s.e, nil
	}
	if s.gone {
		return nil, closedRefusal(StateClosed)
	}
	e, err := m.newEngine(ctx, w, s)
	if err != nil {
		return nil, err
	}
	s.e = e
	return e, nil
}

// newEngine constructs w's engine: its state opened from its directory,
// the policy it opened under, its own short directory under the node's.
func (m *Module) newEngine(ctx context.Context, w Workspace, s *slot) (*engine.Engine, error) {
	if w.StateDir == "" {
		return nil, domain.Internal("coding: workspace "+w.Actor+" has no state directory", nil)
	}
	st, err := statefiles.Open(w.StateDir)
	if err != nil {
		return nil, err
	}
	c := m.engineConfig(w, s)
	c.State = st
	if c.Runtime, err = m.runtimeOf(w.Actor); err != nil {
		_ = st.Close()
		return nil, err
	}
	e, err := engine.New(ctx, c)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	e.Register(OpBrowser, func(ctx context.Context, call engine.Call, args json.RawMessage) (engine.Reply, error) {
		return m.browser(ctx, call, w, e, args)
	})
	return e, nil
}

// engineConfig is the engine's configuration for w: the node's part
// (engineDeps) and the workspace's, its hooks made for it.
func (m *Module) engineConfig(w Workspace, s *slot) engine.Config {
	d := m.d
	c := engineDeps(m, d)
	c.Root, c.Policy = w.Clone, PolicyOf(w).Engine()
	c.Branch, c.Local = w.Branch, w.Local != ""
	c.Author = IdentityOf(refOf(w))
	if d.Output != nil {
		c.Output = func(call string, chunk []byte) { d.Output(w.Actor, call, chunk) }
	}
	if d.Post != nil {
		c.Events = func(ctx context.Context, _ uint64) error {
			e := s.engine()
			if e == nil {
				return nil // closing: nobody is told any more
			}
			return m.w.Wake(ctx, e, hostRef(w), w.Actor, m.post)
		}
	}
	if d.Secrets != nil {
		in := domain.SecretContext{App: w.App, Partition: w.Partition}
		c.Secrets = func(ctx context.Context, ref string) (string, error) { return d.Secrets(ctx, in, ref) }
	}
	return c
}

// runtimeBase is where the workspaces' short directories live: the node's
// Runtime, else under the coding home.
func (m *Module) runtimeBase() string {
	if m.d.Runtime != "" {
		return m.d.Runtime
	}
	if m.d.Git != nil {
		return filepath.Join(m.d.Git.Home(), "run")
	}
	return ""
}

// runtimeOf is actor's own short directory under the base, made.
func (m *Module) runtimeOf(actor string) (string, error) {
	base := m.runtimeBase()
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, runtimeKey(actor))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", domain.Unavailable("coding: the workspace's short directory", err)
	}
	// the actor file goes in first, before the engine puts anything there
	if err := writeActorFile(dir, actor); err != nil {
		return "", domain.Unavailable("coding: the workspace's short directory", err)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return dir, nil
}

// closeEngine closes actor's live engine, if any, with reason (its
// processes killed and their ends recorded, its state let go); ended says
// the workspace ended, so nothing is constructed for it again.
func (m *Module) closeEngine(ctx context.Context, actor, reason string, ended bool) {
	m.mu.Lock()
	s, ok := m.live[actor]
	if ok && !ended {
		delete(m.live, actor)
	}
	m.mu.Unlock()
	if !ok {
		if !ended {
			return
		}
		s = m.slotOf(actor)
	}
	s.mu.Lock()
	e := s.e
	s.e = nil
	if ended {
		s.gone = true
	}
	s.mu.Unlock()
	if e == nil {
		return
	}
	err := e.Close(ctx, reason)
	var un *engine.Unfinished
	switch {
	case errors.As(err, &un):
		// the engine removed nothing at its bound: the directory stays for
		// the next start's sweep (its age guard stands). Only what ended not,
		// by kind, process id and pid, goes in the log: a command line may
		// hold what a model typed, and nothing a session produced goes there.
		for _, u := range un.Left {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's engine closed with something not ended; its runtime directory is left for the next start's sweep",
				slog.String("workspace", actor), slog.String("what", u.What), slog.String("process", u.Process), slog.Int("pid", u.PID))
		}
	case err != nil:
		m.d.Logger.WarnContext(ctx, "coding: a workspace's engine did not close cleanly", slog.String("workspace", actor), slog.Any("error", err))
	case ended:
		// nil: everything the engine reached has ended and it removed t/,
		// ports/, out/ and the root if empty; what is left is Arbor's own
		// file (the actor's), removed with the directory
		m.removeEndedRuntime(ctx, actor)
	}
}

// keptProcesses are w's processes as its state keeps them, read with no
// engine holding it (after its close): none when it has no state yet.
func (m *Module) keptProcesses(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	if w.StateDir == "" {
		return nil, nil
	}
	if _, err := os.Stat(w.StateDir); err != nil {
		return nil, nil
	}
	st, err := statefiles.Open(w.StateDir)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	rows, err := st.ListProcesses(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]engine.ProcessView, 0, len(rows))
	for _, r := range rows {
		out = append(out, engine.ViewOf(r))
	}
	return out, nil
}

// Processes are actor's background processes as its projection shows them:
// its live engine's, none when no engine is live for it.
func (m *Module) Processes(ctx context.Context, actor string) ([]engine.ProcessView, error) {
	m.mu.Lock()
	s, ok := m.live[actor]
	m.mu.Unlock()
	if !ok {
		return nil, nil
	}
	e := s.engine()
	if e == nil {
		return nil, nil
	}
	vs, err := e.Processes(ctx)
	if domain.HasCode(err, engine.CodeClosed) {
		return nil, nil
	}
	return vs, err
}

// localListedProcesses are w's background processes as the workspace listing
// shows them: its live engine's; else, for an open row this node holds, its
// engine's once constructed (which marks lost what a stop left running);
// else, for a closed row whose state is still on this node, what its state
// keeps, read under the lock that guards the engine's construction. A row of
// another node, a pruned or forked one, or a state that is gone lists none.
// A read that fails is logged and lists none: it never fails the listing.
func (m *Module) localListedProcesses(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	if vs, err := m.Processes(ctx, w.Actor); err != nil || len(vs) > 0 {
		return vs, err
	}
	if w.StateDir == "" || w.Node != m.d.Node || (w.State != StateOpen && w.State != StateClosed) {
		return nil, nil
	}
	if _, err := os.Stat(w.StateDir); err != nil {
		return nil, nil
	}
	var vs []engine.ProcessView
	var err error
	if w.State == StateOpen {
		var e *engine.Engine
		if e, err = m.engineFor(ctx, w); err == nil {
			vs, err = e.Processes(ctx)
		}
	} else {
		s := m.slotOf(w.Actor)
		s.mu.Lock()
		if s.e != nil {
			vs, err = s.e.Processes(ctx)
		} else {
			vs, err = m.keptProcesses(ctx, w)
		}
		s.mu.Unlock()
	}
	if err != nil {
		return nil, err
	}
	return vs, nil
}

// localRecover brings back, at a node's start, the engines of the workspaces it
// holds that need one: a state that records a running process (or one it
// cannot read without constructing the engine), a held wait. The engine's
// construction marks the processes a stop left lost, and the wake it owes
// is made at the first watch.
func (m *Module) localRecover(ctx context.Context) {
	ws, err := m.d.Store.Held(ctx, m.d.Node)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the workspaces this node holds could not be read", slog.Any("error", err))
		return
	}
	for _, w := range ws {
		need := false
		if w.StateDir != "" {
			p := engine.PeekRunning(w.StateDir)
			need = p.Running || p.Unknown
		}
		if !need {
			waits, err := m.d.Store.ListWaits(ctx, w.Actor)
			if err != nil {
				m.d.Logger.WarnContext(ctx, "coding: a workspace's held waits could not be read", slog.String("workspace", w.Actor), slog.Any("error", err))
				continue
			}
			need = len(waits) > 0
		}
		if !need {
			continue
		}
		if _, err := m.engineFor(ctx, w); err != nil {
			m.d.Logger.WarnContext(ctx, "coding: a workspace's engine could not be brought back", slog.String("workspace", w.Actor), slog.Any("error", err))
		}
	}
}

// checkpointed is what a final checkpoint did: the head it committed ("":
// nothing to commit) and what it left out.
type checkpointed struct {
	Head    string
	LeftOut LeftOut
	// Save is, of a workspace on a host, what its save did (or why none was
	// asked); nil for a local workspace.
	Save *hostSave
}

// localFinalCheckpoint commits w's dirty tree, if git and the tree are there,
// and records it as the row's head: through its engine when one is live,
// else through git as the engine would.
func (m *Module) localFinalCheckpoint(ctx context.Context, w Workspace, reason string) (*checkpointed, error) {
	g := m.d.Git
	if g == nil {
		return nil, nil // no git: nothing could have changed the tree through the module
	}
	if w.Clone == "" {
		return nil, nil
	}
	if _, err := os.Stat(w.Clone); err != nil {
		return nil, nil
	}
	var h string
	var left LeftOut
	m.mu.Lock()
	s := m.live[w.Actor]
	m.mu.Unlock()
	var e *engine.Engine
	if s != nil {
		e = s.engine()
	}
	if e != nil {
		raw, err := e.Checkpoint(ctx, reason)
		if err != nil {
			return nil, err
		}
		var r engine.Reply
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, domain.Internal("coding: read the checkpoint's reply", err)
		}
		if r.Error != nil {
			return nil, domain.New(r.Error.Code, r.Error.Reason)
		}
		h = r.State.Head
		left = leftOutOf(raw)
	} else {
		hidden, err := files.HiddenMatcher(PolicyOf(w).DenyRead)
		if err != nil {
			return nil, err
		}
		cp, err := g.Hiding(hidden).Checkpoint(ctx, w.Clone, IdentityOf(refOf(w)), reason)
		if err != nil {
			return nil, err
		}
		h, left = cp.Hash, leftOutFrom(cp)
	}
	return &checkpointed{Head: h, LeftOut: left}, nil
}

// leftOutFrom is the row's fact of a checkpoint: the names of the paths it
// left out (path and change, at most LeftOutListed), their number in all and
// whether the tree is dirty by them alone.
func leftOutFrom(cp gitws.Checkpointed) LeftOut {
	l := LeftOut{Total: cp.LeftOutTotal, Hidden: cp.LeftOutHidden, Only: cp.OnlyLeftOut}
	for _, c := range cp.LeftOut {
		if c.Hidden {
			continue // the engine lists protected paths only; a hidden one is never named
		}
		if len(l.Names) < LeftOutListed {
			l.Names = append(l.Names, c.Path+" ("+c.Change+")")
		}
	}
	return l
}

// hideLeftOut is a checkpoint's encoded reply with no hidden path's name in
// it: the engine's result and fact list every path it left out, and its text
// names them; the reply says the protected ones by name as before and the
// hidden ones by their number.
func hideLeftOut(raw json.RawMessage) json.RawMessage {
	var r engine.Reply
	if json.Unmarshal(raw, &r) != nil || r.Error != nil {
		return raw
	}
	var res map[string]json.RawMessage
	if json.Unmarshal(r.Result, &res) != nil {
		return raw
	}
	var all []gitws.ProtectedChange
	if json.Unmarshal(res["left_out"], &all) != nil {
		return raw
	}
	// the engine counts what the owner hides (left_out_hidden) and lists the
	// protected paths alone; a hidden entry in the list is the engine
	// failing its contract, counted here and never passed on
	shown := []gitws.ProtectedChange{}
	strays := 0
	for _, c := range all {
		if c.Hidden {
			strays++
		} else {
			shown = append(shown, c)
		}
	}
	l := leftOutFrom(gitws.Checkpointed{LeftOut: shown, LeftOutTotal: totalOf(res["left_out_total"]), LeftOutHidden: totalOf(res["left_out_hidden"]) + strays})
	if l.Hidden == 0 {
		return raw
	}
	res["left_out"] = mustJSON(shown)
	res["left_out_hidden"] = mustJSON(l.Hidden)
	// the engine's sentence is cut at its marker and rebuilt from the
	// structured list; text that does not carry the marker, or that still
	// names a hidden path, is replaced whole by Arbor's own sentence
	own := fmt.Sprintf("%d protected or hidden path(s) were left out, in the tree and uncommitted, as the workspace's owner's to change: %s", l.Total, l.list())
	var text string
	_ = json.Unmarshal(res["text"], &text)
	if i := strings.Index(text, "; "+strconv.Itoa(l.Total)+" protected or hidden path(s)"); i >= 0 && !namesAny(text[:i], all) {
		text = text[:i] + "; " + own
	} else {
		text = own
	}
	res["text"] = mustJSON(text)
	r.Result = mustJSON(res)
	if r.Fact != nil {
		var body map[string]json.RawMessage
		if json.Unmarshal(r.Fact.Body, &body) == nil {
			if _, ok := body["left_out"]; ok {
				body["left_out"] = mustJSON(shown)
				body["left_out_hidden"] = mustJSON(l.Hidden)
				r.Fact.Body = mustJSON(body)
			}
		}
	}
	out, err := engine.Encode(r, nil)
	if err != nil {
		return raw
	}
	return out
}

// namesAny says text names a path of the hidden ones among changes.
func namesAny(text string, changes []gitws.ProtectedChange) bool {
	for _, c := range changes {
		if c.Hidden && strings.Contains(text, c.Path) {
			return true
		}
	}
	return false
}

// hideHiddenNames is the one place an engine refusal is made fit for the
// agent, the ledger and the log: the paths the owner hides are never named
// (hideRefusalDetails), and a checkpoint's left-out set says them by number
// (hideLeftOut).
func hideHiddenNames(raw json.RawMessage) json.RawMessage {
	return hideLeftOut(hideRefusal(raw))
}

// hideRefusal is the encoded reply with the names of hidden paths taken out
// of its error's details: the detail's kind stays, its path value goes, so
// the agent reads that a hidden path is why and how many (hidden_total), the
// code and the reason unchanged.
func hideRefusal(raw json.RawMessage) json.RawMessage {
	var r engine.Reply
	if json.Unmarshal(raw, &r) != nil || r.Error == nil || !hasHidden(r.Error.Details) {
		return raw
	}
	r.Error.Details = withoutHiddenNames(r.Error.Details)
	out, err := engine.Encode(r, nil)
	if err != nil {
		return raw
	}
	return out
}

// hideRefusalErr is err with the names of hidden paths taken out of the
// details of the engine's error it carries (the same, a copy).
func hideRefusalErr(err error) error {
	e := fault.As(err)
	if e == nil || !hasHidden(e.Details) {
		return err
	}
	return fault.New(e.Code, e.Reason).WithRetryable(e.Retryable).WithDetails(withoutHiddenNames(e.Details)...)
}

// detailHiddenPath is the detail the engine's refusals carried before v0.13.0
// (the engine says a count now, hidden_total): a second line of defence, in
// case one comes by.
const detailHiddenPath = "hidden_path"

func hasHidden(ds []fault.Detail) bool {
	for _, d := range ds {
		if d.Code == detailHiddenPath || d.Code == gitws.DetailHiddenCommit {
			return true
		}
	}
	return false
}

func withoutHiddenNames(ds []fault.Detail) []fault.Detail {
	out := make([]fault.Detail, len(ds))
	for i, d := range ds {
		switch d.Code {
		case detailHiddenPath:
			d.Value = "" // the path; Message is its change
		case gitws.DetailHiddenCommit:
			d.Message = "a commit that carries a path the owner hides" // Message was the path
		}
		out[i] = d
	}
	return out
}

func totalOf(raw json.RawMessage) int {
	var n int
	_ = json.Unmarshal(raw, &n)
	return n
}

// leftOutOf reads the left-out fact from the encoded reply of the engine's
// Checkpoint: its result says them every time (an empty list for none).
func leftOutOf(raw json.RawMessage) LeftOut {
	var r struct {
		Result struct {
			LeftOut      []gitws.ProtectedChange `json:"left_out"`
			LeftOutTotal int                     `json:"left_out_total"`
			LeftHidden   int                     `json:"left_out_hidden"`
			OnlyLeftOut  bool                    `json:"only_left_out"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return LeftOut{}
	}
	return leftOutFrom(gitws.Checkpointed{LeftOut: r.Result.LeftOut, LeftOutTotal: r.Result.LeftOutTotal, LeftOutHidden: r.Result.LeftHidden, OnlyLeftOut: r.Result.OnlyLeftOut})
}

// recordLeftOut keeps a checkpoint's left-out fact on w's row when it
// differs from what the row holds: the last checkpoint's fact stands. A row
// that closed meanwhile keeps its own.
func (m *Module) recordLeftOut(ctx context.Context, w Workspace, l LeftOut) error {
	if l.equal(w.LeftOut) {
		return nil
	}
	if err := m.d.Store.SetLeftOut(ctx, w.Actor, l); err != nil && !domain.HasCode(err, CodeWorkspaceState) {
		return err
	}
	return nil
}

// closedRefusal is the refusal of an operation on a workspace that is not
// open.
func closedRefusal(state string) error {
	return domain.Conflict(engine.CodeClosed, "the workspace is "+state+": its actor ended").WithRetryable(false)
}
