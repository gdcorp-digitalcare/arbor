// Package host is what an embedder of the workspace engine in Arbor keeps
// around it: the engine holds nobody's call (it says whether a process's
// condition holds and what happened to its processes, as events), so the
// agent's held wait on a process is kept here, in the embedder's store
// (Store, coding_wait), answered when a notice reads the processes, and
// timed out by the embedder's tick. Here too are the wire names the
// workspace actor reads (the reply's held and answers, the notice), which
// the engine no longer has, the mapping of who asked for a shell command to
// the approval the engine is to run it under, and the words that tell the
// agent which of its tools reads what the engine kept (Guide).
//
// An engine is one workspace's: every call that needs one is handed the
// workspace's engine. It has one embedder, the coding module (the
// workspaces on the node). It imports the engine and its error, and nothing
// of Arbor's.
package host

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/fault"
)

// The wire names of the workspace actor's notice (the SDK's workspace.ts).
const (
	// ActionNotice is the process operation's action the workspace's step
	// makes of a notice: every held wait whose condition holds answered.
	ActionNotice = "notice"
	// NoticeKind is the kind of the message posted to the workspace when
	// its processes moved.
	NoticeKind = "coding.process"
	// DefaultWaitTimeout is how long a wait holds when it names none.
	DefaultWaitTimeout = 120 * time.Second
	// CodeWaitUnavailable is a wait that would hold on an embedder that
	// keeps no waits.
	CodeWaitUnavailable = "unavailable.coding_wait"
)

// AskingCall is the call an operation message carries: no token, so what
// the workspace's ledger shows answers nothing.
type AskingCall struct {
	ID    string `json:"id"`
	Agent string `json:"agent"`
}

// PendingAnswer is a held call a notice answers: the workspace answers it
// through the module's answer method.
type PendingAnswer struct {
	Agent  string          `json:"agent"`
	CallID string          `json:"call_id"`
	Result json.RawMessage `json:"result"`
}

// Reply is an operation's reply as the workspace actor reads it: the
// engine's, and whether the asking call is held (a process wait that does
// not hold yet: the workspace answers nothing now) and the held calls the
// reply answers (a notice's).
type Reply struct {
	engine.Reply
	Held    bool            `json:"held,omitempty"`
	Answers []PendingAnswer `json:"answers,omitempty"`
}

// Encode is r as the workspace reads it.
func Encode(r Reply, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

// SessionRef is whose a workspace is: the session, its app and its
// partition, as the embedder's post of a notice names it.
type SessionRef struct {
	ID        string
	App       string
	Partition string
}

// Post posts the workspace actor a process notice.
type Post func(ctx context.Context, s SessionRef, actor string) error

// Deps are what the waits are kept over.
type Deps struct {
	// Store keeps the held waits; nil refuses a wait that would hold
	// (CodeWaitUnavailable).
	Store Store
	// Session is the session of a workspace actor, from the embedder's
	// record of it: where a timed-out wait's notice is posted. Nil: the
	// wait's session id alone.
	Session func(ctx context.Context, actor string) (SessionRef, error)
	Clock   engine.Clock
	IDs     engine.IDGen
	// MaxTimeout is the embedder's ceiling over a wait's timeout (0: the
	// policy's and the engine's alone).
	MaxTimeout time.Duration
	Logger     *slog.Logger
}

// Waits holds the agents' waits on the processes of an embedder's
// workspaces, each of its own engine. Safe for concurrent use.
type Waits struct {
	d Deps

	mu     sync.Mutex
	actors map[string]*actorState
}

// actorState is what Waits keeps of one workspace in memory: its place in
// the engine's events, the processes' signatures its last notice showed,
// whether a notice is posted and not yet read, and whether one is owed.
type actorState struct {
	mu      sync.Mutex
	cursor  engine.Cursor
	shown   map[string]string
	noticed bool
	owed    bool
	session SessionRef
}

// New builds the waits over d.
func New(d Deps) (*Waits, error) {
	if d.Clock == nil || d.IDs == nil {
		return nil, fault.Internal("coding waits: a clock and ids are required", nil)
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	return &Waits{d: d, actors: map[string]*actorState{}}, nil
}

// Store is the waits' store, nil when none is kept.
func (w *Waits) Store() Store { return w.d.Store }

func (w *Waits) stateOf(actor string) *actorState {
	w.mu.Lock()
	defer w.mu.Unlock()
	st, ok := w.actors[actor]
	if !ok {
		st = &actorState{shown: map[string]string{}}
		w.actors[actor] = st
	}
	return st
}

// Forget drops what is kept of a workspace in memory (its place in its
// engine's events, what its last notice showed): the workspace's engine is
// gone, and another engine numbers its events afresh.
func (w *Waits) Forget(actor string) { w.forget(actor) }

func (w *Waits) forget(actor string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.actors, actor)
}

// ---- the process operation ------------------------------------------------------------------

type processArgs struct {
	Action  string      `json:"action"`
	ID      string      `json:"id"`
	Until   string      `json:"until"`
	Pattern string      `json:"pattern"`
	Timeout float64     `json:"timeout"`
	Call    *AskingCall `json:"call"`
}

// Runner is the workspace a Waits works through: the engine's operations as
// the node's layers see them, wherever the workspace runs. *engine.Engine is
// one; the module's place hands the others.
type Runner interface {
	Do(ctx context.Context, call engine.Call, op string, args json.RawMessage) (engine.Reply, error)
	Policy() engine.Policy
	Processes(ctx context.Context) ([]engine.ProcessView, error)
	EventsAfter(ctx context.Context, from engine.Cursor, limit int) (engine.EventRead, error)
}

var _ Runner = (*engine.Engine)(nil)

// Checker is a Runner whose processes carry no watches of their own: a
// workspace on a host, where the daemon installs a watch only when a command
// starts and the node reads the output itself. For an output wait it says
// whether the process has printed a line matching the wait's pattern, once,
// without waiting; a Runner that is not a Checker (the engine) is read through
// its processes' watches, as before.
type Checker interface {
	CheckOutput(ctx context.Context, wt Wait) (line string, matched bool, err error)
}

// checked is row as the waits read it for wt: for an output wait on a Checker,
// with the line it found as a matched watch (a failed check leaves the row as
// it is: the next pass looks again); any other row, and any other Runner,
// unchanged.
func (w *Waits) checked(ctx context.Context, e Runner, row engine.ProcessView, wt Wait) engine.ProcessView {
	c, ok := e.(Checker)
	if !ok || wt.Until != engine.UntilOutput || wt.Pattern == "" {
		return row
	}
	line, matched, err := c.CheckOutput(ctx, wt)
	if err != nil {
		w.d.Logger.DebugContext(ctx, "coding: a wait's output could not be checked", slog.String("workspace", wt.Actor), slog.String("process", wt.Process), slog.Any("error", err))
		return row
	}
	if !matched {
		return row
	}
	row.Watches = append(append([]engine.Watch(nil), row.Watches...), engine.Watch{Pattern: wt.Pattern, Matched: true, Line: line})
	return row
}

// Process performs the process operation's wait and notice on the
// workspace actor of session s, whose engine is e; handled is false for
// every other action, which the caller sends to the engine as it is. A
// refusal is the error, as the engine's handlers answer one.
func (w *Waits) Process(ctx context.Context, call engine.Call, e Runner, actor string, s SessionRef, args json.RawMessage) (Reply, bool, error) {
	var a processArgs
	if err := engine.DecodeArgs(args, &a); err != nil {
		return Reply{}, false, nil // the engine refuses it as it refuses any
	}
	switch a.Action {
	case engine.ActionWait:
		r, err := w.wait(ctx, call, e, actor, s, a, args)
		return r, true, err
	case ActionNotice:
		r, err := w.notice(ctx, e, actor)
		return r, true, err
	}
	return Reply{}, false, nil
}

// ask is the engine's wait, and whether it says the condition does not
// hold yet.
func (w *Waits) ask(ctx context.Context, call engine.Call, e Runner, args json.RawMessage) (engine.Reply, bool, error) {
	r, err := e.Do(ctx, call, engine.OpProcess, args)
	if err != nil {
		return engine.Reply{}, false, err
	}
	var res struct {
		Waiting bool `json:"waiting"`
	}
	_ = json.Unmarshal(r.Result, &res)
	return Guide(engine.OpProcess, r), res.Waiting, nil
}

// wait answers the condition when it holds or can no longer hold; else it
// holds the agent's call: the pattern of an output wait watched by the
// engine, the wait kept with its deadline, the call answered by a later
// notice.
func (w *Waits) wait(ctx context.Context, call engine.Call, e Runner, actor string, s SessionRef, a processArgs, args json.RawMessage) (Reply, error) {
	plain := without(args, "call", "timeout")
	r, waiting, err := w.ask(ctx, call, e, plain)
	if err != nil || !waiting {
		return Reply{Reply: r}, err
	}
	if a.Call == nil || a.Call.ID == "" || a.Call.Agent == "" {
		return Reply{}, fault.Invalid("wait holds an agent's call; an actor follows the workspace's coding.process entries instead")
	}
	if w.d.Store == nil {
		return Reply{}, fault.New(CodeWaitUnavailable, "this node keeps no held waits: ask again later, or read the process's output").WithRetryable(false)
	}
	if a.Until == engine.UntilOutput {
		// the engine watches the pattern from now on, so the line that
		// answers the wait is kept even when nobody asks at once
		watch, werr := e.Do(ctx, call, engine.OpProcess, mustJSON(map[string]any{
			"action": engine.ActionWatch, "id": a.ID, "name": watchName(w.d.IDs.NewID()), "pattern": a.Pattern}))
		var res struct {
			Matched bool `json:"matched"`
		}
		if werr == nil {
			_ = json.Unmarshal(watch.Result, &res)
		}
		if werr != nil || res.Matched {
			// ended in the meantime, or printed it already: ask again
			again, still, err := w.ask(ctx, call, e, plain)
			if err != nil {
				return Reply{}, err
			}
			if !still {
				return Reply{Reply: again}, nil
			}
			if werr != nil {
				return Reply{}, werr
			}
		}
	}
	wt := Wait{ID: w.d.IDs.NewID(), Actor: actor, Session: s.ID, Process: a.ID, Until: a.Until, Pattern: a.Pattern,
		Agent: a.Call.Agent, Call: a.Call.ID, Deadline: w.d.Clock.Now().Add(w.timeout(e.Policy(), a.Timeout))}
	if err := w.d.Store.AddWait(ctx, wt); err != nil {
		return Reply{}, err
	}
	// what moved between the first ask and the row is answered now: the
	// notice it raised may have read no row yet
	again, still, err := w.ask(ctx, call, e, plain)
	if err != nil {
		return Reply{}, err
	}
	if !still {
		if err := w.d.Store.RemoveWaits(ctx, actor, []string{wt.ID}); err != nil {
			return Reply{}, err
		}
		return Reply{Reply: again}, nil
	}
	return Reply{Held: true, Reply: engine.Reply{Result: mustJSON(map[string]any{"held": true, "text": fmt.Sprintf("waiting for process %s until %s", a.ID, a.Until)})}}, nil
}

// timeout is a wait's timeout: asked, the default, held to the policy's,
// the engine's and the embedder's ceiling.
func (w *Waits) timeout(p engine.Policy, asked float64) time.Duration {
	ceiling := engine.DefaultMaxTimeout
	if p.Shell != nil && p.Shell.MaxTimeout > 0 {
		ceiling = time.Duration(p.Shell.MaxTimeout)
	}
	if w.d.MaxTimeout > 0 && ceiling > w.d.MaxTimeout {
		ceiling = w.d.MaxTimeout
	}
	d := DefaultWaitTimeout
	if asked > 0 {
		d = time.Duration(asked * float64(time.Second))
	}
	return min(d, ceiling)
}

// watchName is a watch's name made of an id: the engine's name rule
// (letters, digits and ._:-, at most 64, a letter or digit first).
func watchName(id string) string {
	var b strings.Builder
	b.WriteString("wait-")
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == ':', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := b.String()
	if len(name) > engine.MaxWatchName {
		name = name[:engine.MaxWatchName]
	}
	return name
}

// ---- the notice -----------------------------------------------------------------------------

// notice is the workspace's step on a notice: the events read (so the
// engine wakes the workspace again), every wait whose condition holds, or
// whose deadline passed, answered from the processes' rows and removed, the
// processes' state for the projection, and one fact of what moved since the
// last notice.
func (w *Waits) notice(ctx context.Context, e Runner, actor string) (Reply, error) {
	st := w.stateOf(actor)
	st.mu.Lock()
	st.noticed, st.owed = false, false
	_, err := w.drain(ctx, e, actor, st)
	st.mu.Unlock()
	if err != nil {
		return Reply{}, err
	}
	rows, err := e.Processes(ctx)
	if err != nil {
		return Reply{}, err
	}
	byID := map[string]engine.ProcessView{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	var answers []PendingAnswer
	if w.d.Store != nil {
		waits, err := w.d.Store.ListWaits(ctx, actor)
		if err != nil {
			return Reply{}, err
		}
		now := w.d.Clock.Now()
		var done []string
		for _, wt := range waits {
			row, ok := byID[wt.Process]
			var res map[string]any
			if ok {
				if res, ok = waitResult(w.checked(ctx, e, row, wt), wt, now, true, outputBytes(ctx, e, row)); !ok {
					continue
				}
			} else {
				res = map[string]any{"id": wt.Process, "text": fmt.Sprintf("process %s is no longer in this workspace", wt.Process)}
			}
			answers = append(answers, PendingAnswer{Agent: wt.Agent, CallID: wt.Call, Result: mustJSON(res)})
			done = append(done, wt.ID)
		}
		if len(done) > 0 {
			if err := w.d.Store.RemoveWaits(ctx, actor, done); err != nil {
				return Reply{}, err
			}
		}
	}
	var moved []engine.ProcessView
	vs := make([]engine.ProcessView, 0, len(rows))
	st.mu.Lock()
	for _, r := range rows {
		vs = append(vs, r)
		sig := r.State + "|" + joinInts(r.Ports)
		if st.shown[r.ID] != sig {
			st.shown[r.ID] = sig
			moved = append(moved, r)
		}
	}
	st.mu.Unlock()
	reply := Reply{Answers: answers, Reply: engine.Reply{Result: mustJSON(map[string]any{"answered": len(answers)}), State: engine.StateDelta{Processes: vs}}}
	if len(moved) > 0 {
		reply.Fact = &engine.Fact{Kind: engine.FactProcess, Body: mustJSON(map[string]any{"processes": moved})}
	}
	return reply, nil
}

// Readiness is what a pass over a workspace's processes finds: its held
// waits, which of them a notice would answer now (their condition holds, can
// no longer hold, their process is gone or their deadline passed), its
// processes and their signature, and whether any still runs.
type Readiness struct {
	Waits      []Wait
	Answerable []string
	Processes  []engine.ProcessView
	Signature  string
	Running    bool
}

// Ready reads the workspace's processes and judges each held wait as a notice
// would, answering nothing and removing nothing: the poll of a workspace whose
// engine cannot wake the node decides from it whether to post a notice.
func (w *Waits) Ready(ctx context.Context, e Runner, actor string) (Readiness, error) {
	rows, err := e.Processes(ctx)
	if err != nil {
		return Readiness{}, err
	}
	rd := Readiness{Processes: rows, Signature: Signature(rows)}
	byID := map[string]engine.ProcessView{}
	for _, r := range rows {
		byID[r.ID] = r
		rd.Running = rd.Running || r.State == engine.ProcessRunning
	}
	if w.d.Store == nil {
		return rd, nil
	}
	if rd.Waits, err = w.d.Store.ListWaits(ctx, actor); err != nil {
		return Readiness{}, err
	}
	now := w.d.Clock.Now()
	for _, wt := range rd.Waits {
		if row, ok := byID[wt.Process]; ok {
			if _, ok := waitResult(w.checked(ctx, e, row, wt), wt, now, true, 0); !ok {
				continue
			}
		}
		rd.Answerable = append(rd.Answerable, wt.ID)
	}
	return rd, nil
}

// Signature is what a notice shows of a set of processes: each one's id, state,
// exit and ports, in the order of their ids. Two reads with the same signature
// show the actor nothing new.
func Signature(rows []engine.ProcessView) string {
	parts := make([]string, 0, len(rows))
	for _, r := range rows {
		exit := ""
		if r.Exit != nil {
			exit = strconv.Itoa(*r.Exit)
		}
		parts = append(parts, r.ID+"|"+r.State+"|"+exit+"|"+joinInts(r.Ports))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

// waitResult is a wait's answer when its condition holds now (or can no
// longer hold, or its deadline passed: timeouts true reads the deadline).
// kept is the bytes of an ended process's whole output the workspace still
// keeps to read (0: none, or the workspace is gone).
func waitResult(row engine.ProcessView, w Wait, now time.Time, timeouts bool, kept int64) (map[string]any, bool) {
	base := map[string]any{"id": row.ID, "state": row.State}
	switch w.Until {
	case engine.UntilListen:
		if len(row.Ports) > 0 {
			base["port"], base["ports"] = row.Ports[0], row.Ports
			base["text"] = fmt.Sprintf("process %s is listening on port %d (http://localhost:%d)", row.ID, row.Ports[0], row.Ports[0])
			return base, true
		}
	case engine.UntilOutput:
		for _, wt := range row.Watches {
			if wt.Pattern == w.Pattern && wt.Matched {
				base["line"], base["text"] = wt.Line, fmt.Sprintf("process %s printed: %s", row.ID, wt.Line)
				return base, true
			}
		}
	}
	if row.State != "" && row.State != engine.ProcessRunning {
		exit := 0
		if row.Exit != nil {
			exit = *row.Exit
		}
		text := fmt.Sprintf("process %s %s with exit code %d", row.ID, row.State, exit)
		if row.State == engine.ProcessLost {
			// no exit code came: the reason is what is known
			base["reason"] = row.Reason
			text = fmt.Sprintf("process %s was lost (%s)", row.ID, row.Reason)
		} else {
			base["exit"] = exit
		}
		if w.Until != engine.UntilExit {
			text += fmt.Sprintf(", before it was %s", map[string]string{engine.UntilListen: "listening", engine.UntilOutput: "printing a match"}[w.Until])
		}
		if kept > 0 {
			// the engine keeps an ended process's whole output; its own
			// action reads it
			base["output_bytes"] = kept
			text += fmt.Sprintf("; its output is kept (%d bytes): %s", kept, readOutput(row.ID))
		}
		base["text"] = text
		return base, true
	}
	if timeouts && !now.Before(w.Deadline) {
		base["timed_out"] = true
		base["text"] = fmt.Sprintf("process %s is still running after the wait's timeout (until %s did not hold); wait again, read its output, or kill it", row.ID, w.Until)
		return base, true
	}
	return nil, false
}

// outputBytes is the size of an ended process's whole output as its engine
// keeps it, 0 for a running one or one that printed nothing: the engine's
// own wait on an ended process says it.
func outputBytes(ctx context.Context, e Runner, row engine.ProcessView) int64 {
	if row.State == "" || row.State == engine.ProcessRunning {
		return 0
	}
	r, err := e.Do(ctx, engine.Call{}, engine.OpProcess, mustJSON(map[string]any{"action": engine.ActionWait, "id": row.ID, "until": engine.UntilExit}))
	if err != nil || r.Error != nil {
		return 0
	}
	var res struct {
		Bytes int64 `json:"output_bytes"`
	}
	_ = json.Unmarshal(r.Result, &res)
	return res.Bytes
}

// ---- the wake -------------------------------------------------------------------------------

// drain reads the workspace's events to their end from its cursor (the
// read is what lets the engine wake the workspace again), and says whether
// any of them is worth a notice. st.mu is held.
func (w *Waits) drain(ctx context.Context, e Runner, actor string, st *actorState) (worth bool, err error) {
	var matched bool
	for range 64 {
		read, err := e.EventsAfter(ctx, st.cursor, 0)
		if err != nil {
			return false, err
		}
		st.cursor = read.At
		if read.Gap {
			worth = true
		}
		for _, ev := range read.Events {
			switch ev.Kind {
			case engine.EventStarted:
				// a start answers no wait: the reply that started it said so
			case engine.EventMatched:
				matched = true
			default:
				worth = true
			}
		}
		if read.Gap || read.At.Seq >= read.Last {
			break
		}
	}
	if matched && !worth && w.d.Store != nil {
		// a match answers a held wait, and nothing else asked for it
		waits, err := w.d.Store.ListWaits(ctx, actor)
		if err != nil {
			return true, nil // a notice too many is harmless
		}
		worth = len(waits) > 0
	}
	return worth, nil
}

// Wake is the engine's wake (engine.Config.Events) for an embedder: the
// events of the workspace actor's engine e read, and, when one of them may
// answer a held wait or change what the workspace shows (an end, a port, a
// match a wait asked for, a lost process), post called to tell the
// workspace, once until a notice reads it. A post that fails is owed: Tick
// makes it again.
func (w *Waits) Wake(ctx context.Context, e Runner, s SessionRef, actor string, post Post) error {
	st := w.stateOf(actor)
	st.mu.Lock()
	worth, err := w.drain(ctx, e, actor, st)
	if err == nil && worth {
		st.owed, st.session = true, s
	}
	st.mu.Unlock()
	if err != nil {
		return err
	}
	if !worth {
		return nil
	}
	return w.tell(ctx, s, actor, post)
}

// tell posts a notice to the workspace unless one is posted and not yet
// read; a post that fails stays owed.
func (w *Waits) tell(ctx context.Context, s SessionRef, actor string, post Post) error {
	if !w.Nudge(actor) {
		return nil
	}
	if err := post(ctx, s, actor); err != nil {
		w.Unmark(actor)
		return err
	}
	st := w.stateOf(actor)
	st.mu.Lock()
	st.owed = false
	st.mu.Unlock()
	return nil
}

// Nudge says the caller is to post a notice to the workspace (and marks
// one posted): false when one is posted already and not yet read.
func (w *Waits) Nudge(actor string) bool {
	st := w.stateOf(actor)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.noticed {
		return false
	}
	st.noticed = true
	return true
}

// Unmark takes back a Nudge whose post failed.
func (w *Waits) Unmark(actor string) {
	st := w.stateOf(actor)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.noticed = false
}

// Due are the waits past their deadline now.
func (w *Waits) Due(ctx context.Context) ([]Wait, error) {
	if w.d.Store == nil {
		return nil, nil
	}
	return w.d.Store.DueWaits(ctx, w.d.Clock.Now())
}

// Tick is the embedder's watcher's pass: each workspace with a wait past
// its deadline, or a notice owed (a post that failed), told through post,
// once until a notice reads it. A failed post is logged and made again on
// the next pass.
func (w *Waits) Tick(ctx context.Context, post Post) error {
	due, err := w.Due(ctx)
	if err != nil {
		return err
	}
	told := map[string]bool{}
	for _, wt := range due {
		if told[wt.Actor] {
			continue
		}
		told[wt.Actor] = true
		s := SessionRef{ID: wt.Session}
		if w.d.Session != nil {
			if got, err := w.d.Session(ctx, wt.Actor); err == nil {
				s = got
			}
		}
		if err := w.tell(ctx, s, wt.Actor, post); err != nil {
			w.d.Logger.WarnContext(ctx, "coding: a wait's timeout notice was not posted", slog.String("workspace", wt.Actor), slog.Any("error", err))
		}
	}
	w.mu.Lock()
	owed := map[string]SessionRef{}
	for actor, st := range w.actors {
		st.mu.Lock()
		if st.owed && !st.noticed {
			owed[actor] = st.session
		}
		st.mu.Unlock()
	}
	w.mu.Unlock()
	for actor, s := range owed {
		if told[actor] {
			continue
		}
		if err := w.tell(ctx, s, actor, post); err != nil {
			w.d.Logger.WarnContext(ctx, "coding: a process notice was not posted", slog.String("workspace", actor), slog.Any("error", err))
		}
	}
	return nil
}

// ---- a workspace's end ----------------------------------------------------------------------

// Ended answers every held wait of a workspace that is closing, from its
// processes as its engine's end left them (processes reads them: the
// engine's Close marked the running ones killed): a wait whose process
// still reads running is answered as timed out, the workspace closed. The
// waits are removed, and what is kept of the workspace in memory forgotten.
func (w *Waits) Ended(ctx context.Context, actor string, processes func(ctx context.Context) ([]engine.ProcessView, error)) ([]PendingAnswer, error) {
	defer w.forget(actor)
	if w.d.Store == nil {
		return nil, nil
	}
	waits, err := w.d.Store.ListWaits(ctx, actor)
	if err != nil || len(waits) == 0 {
		return nil, err
	}
	var rows []engine.ProcessView
	if processes != nil {
		if rows, err = processes(ctx); err != nil {
			return nil, err
		}
	}
	byID := map[string]engine.ProcessView{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	now := w.d.Clock.Now()
	out := make([]PendingAnswer, 0, len(waits))
	ids := make([]string, 0, len(waits))
	for _, wt := range waits {
		row := byID[wt.Process]
		res, ok := waitResult(row, wt, now, false, 0)
		if !ok || row.ID == "" {
			res = map[string]any{"id": wt.Process, "state": row.State, "timed_out": true, "reason": "the workspace closed",
				"text": fmt.Sprintf("the workspace closed while process %s ran (until %s did not hold)", wt.Process, wt.Until)}
		}
		out = append(out, PendingAnswer{Agent: wt.Agent, CallID: wt.Call, Result: mustJSON(res)})
		ids = append(ids, wt.ID)
	}
	if err := w.d.Store.RemoveWaits(ctx, actor, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteActor removes the workspace's waits.
func (w *Waits) DeleteActor(ctx context.Context, actor string) (int, error) {
	w.forget(actor)
	if w.d.Store == nil {
		return 0, nil
	}
	return w.d.Store.DeleteActor(ctx, actor)
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func joinInts(xs []int) string {
	s := make([]string, len(xs))
	for i, x := range xs {
		s[i] = strconv.Itoa(x)
	}
	return strings.Join(s, ", ")
}

// ---- the words of the next call -------------------------------------------------------------

// The engine says what it kept (a foreground command's whole output, an
// ended process's output) and leaves the wording of the next step to the
// tool layer: these are the agent's tools that read it.

// readOutput is the call that reads an ended process's whole output.
func readOutput(id string) string {
	return fmt.Sprintf("read it with ws_process action=\"output\" id=%q", id)
}

// keptOutput is the engine's line for a foreground command's whole output.
var keptOutput = regexp.MustCompile(`\[the whole output \((\d+) characters\) is kept as ([0-9A-Za-z]+)\]`)

// toolNames puts the agent's tools back where the engine names its own
// operation: the words v0.2.0's engine said, the tool layer's now.
var toolNames = strings.NewReplacer(
	"kill one first (the process operation, action kill)", "kill one (ws_process kill) first",
	"ask whether it is ready with the process operation, {action:", "ask whether it is ready with ws_process {action:",
	"wait for it with the process operation, {action:", "wait for it with ws_process {action:",
	"name the process: id (the process operation, action list, gives them)", "name the process: id (from ws_process list)",
	"; list the directory above it to see what is there", "; check it with ws_list",
	"Commit again naming each file itself (paths), or without paths to commit everything", "Call ws_commit again with each unstaged file itself in paths, or without paths to commit everything",
)

// Guide is r in the words of the agent's tools: the engine's operation
// named as the ws_ tool that makes it, in a result's text and a refusal's
// reason, and the call that reads what the engine kept named: a
// foreground command's whole output (ws_read path="artifact:<ref>") and an
// ended process's output (ws_process action="output"). Any other reply is
// unchanged.
func Guide(op string, r engine.Reply) engine.Reply {
	if r.Error != nil {
		if named := toolNames.Replace(r.Error.Reason); named != r.Error.Reason {
			e := *r.Error
			e.Reason = named
			r.Error = &e
		}
		return r
	}
	if len(r.Result) == 0 {
		return r
	}
	var res map[string]json.RawMessage
	if json.Unmarshal(r.Result, &res) != nil {
		return r
	}
	var text string
	if json.Unmarshal(res["text"], &text) != nil || text == "" {
		return r
	}
	changed := toolNames.Replace(text)
	switch op {
	case engine.OpShell:
		changed = keptOutput.ReplaceAllString(changed, `[the whole output ($1 characters) is stored: read it with ws_read path="artifact:$2"]`)
	case engine.OpProcess:
		var id string
		_ = json.Unmarshal(res["id"], &id)
		if _, kept := res["output_bytes"]; kept && id != "" && !strings.Contains(changed, "ws_process action=") {
			changed += ": " + readOutput(id)
		}
	}
	if changed == text {
		return r
	}
	res["text"] = mustJSON(changed)
	r.Result = mustJSON(res)
	return r
}

// GuidedRefusal is err as the reply an agent reads (engine.Refusal), in
// the words of its tools (Guide); a failure of the node's own stays the
// error.
func GuidedRefusal(op string, err error) (json.RawMessage, error) {
	r, err := engine.Refusal(err)
	if err != nil {
		return nil, err
	}
	return engine.Encode(Guide(op, r), nil)
}
