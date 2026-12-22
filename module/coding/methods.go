package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
)

// The lifecycle methods the workspace calls beside the operations.
const (
	MethodOpen       = "open"
	MethodClose      = "close"
	MethodCheckpoint = "checkpoint"
	MethodAnswer     = "answer"
	// MethodHost answers the notice that a workspace's host is open or lost
	// (HostNoticeKind); it is idempotent.
	MethodHost = "host"
	// MethodAsked says whether the agent's held call is still waiting on
	// this workspace ({agent, call_id}: result {asked}). The workspace actor
	// asks it before it performs an operation it queued, so a call that was
	// answered or timed out meanwhile is dropped, not performed.
	MethodAsked = "asked"
)

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// methods are the workspace's methods: the operations and the lifecycle.
func (m *Module) methods() map[string]module.Method {
	out := map[string]module.Method{
		MethodOpen:       m.openMethod,
		MethodClose:      m.closeMethod,
		MethodCheckpoint: m.checkpointMethod,
		MethodAnswer:     m.answerMethod,
		MethodHost:       m.hostMethod,
		MethodAsked:      m.askedMethod,
	}
	for _, op := range Operations() {
		op := op
		out[op] = func(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
			var a struct {
				At string `json:"at,omitempty"`
			}
			if len(args) > 0 && string(args) != "null" {
				if err := json.Unmarshal(args, &a); err != nil {
					return engine.Encode(engine.Refusal(domain.Invalid("the operation's args are an object: " + err.Error())))
				}
			}
			w, err := m.Ready(ctx, call.Actor, a.At)
			if err != nil {
				return engine.Encode(engine.Refusal(err))
			}
			raw, err := m.operate(ctx, call, w, op, args)
			raw = pathNote(op, args, hideHiddenNames(raw))
			if err != nil {
				return nil, err
			}
			return raw, m.followHead(ctx, w, raw)
		}
	}
	return out
}

// followHead records the head a reply's state carries as the row's, when
// it moved (a commit, a checkout, a checkpoint): the engine keeps no row.
// A row that closed meanwhile keeps its head.
func (m *Module) followHead(ctx context.Context, w Workspace, raw json.RawMessage) error {
	var r struct {
		State struct {
			Head string `json:"head"`
		} `json:"state"`
	}
	if json.Unmarshal(raw, &r) != nil || r.State.Head == "" || r.State.Head == w.Head {
		return nil
	}
	if err := m.d.Store.SetHead(ctx, w.Actor, r.State.Head); err != nil && !domain.HasCode(err, CodeWorkspaceState) {
		return err
	}
	return nil
}

// followLeftOut records what a checkpoint's reply says it left out as the
// row's fact, when it moved. A reply that is a refusal says nothing.
func (m *Module) followLeftOut(ctx context.Context, w Workspace, raw json.RawMessage) error {
	var r struct {
		Error *struct{} `json:"error"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Error != nil {
		return nil
	}
	return m.recordLeftOut(ctx, w, leftOutOf(raw))
}

// operate performs op of w through its place, with what is the node's
// around it: a process wait or notice through the module's waits, a shell
// command under the approval its asker carries (host.ShellAsk), a push
// refused for a credential beside commands under no sandbox, the call that
// reads what the engine kept named in its text (host.Guide), the row's
// left-out fact on the status. The place only runs the operation.
func (m *Module) operate(ctx context.Context, call module.CallInfo, w Workspace, op string, args json.RawMessage) (json.RawMessage, error) {
	p := m.placeOf(w)
	if w.Host.Remote() {
		// an operation on a host that is stopped or lost starts it or builds it
		// again, and waits; on an open one it is the host's sign of use
		var err error
		if w, err = m.revive(ctx, w); err != nil {
			return engine.Encode(engine.Refusal(err))
		}
		p = m.placeOf(w)
		if rp, ok := p.(remotePlace); ok {
			p = rp.forAgent() // an agent's call: its changing operations are recorded as sent
		}
	}
	if err := p.Reach(ctx, w); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	done, berr := m.callBegan(ctx, w)
	if berr != nil {
		return engine.Encode(engine.Refusal(berr))
	}
	defer done()
	c := callOf(call)
	switch op {
	case engine.OpProcess:
		var runner host.Runner = placeRunner{p: p, w: w}
		if w.Host.Remote() {
			var err error
			if args, err = m.byWatchName(w, args); err != nil {
				return host.GuidedRefusal(op, err)
			}
			runner = m.hostedRunner(p, w)
		}
		r, handled, err := m.w.Process(ctx, c, runner, w.Actor, hostRef(w), args)
		if !handled {
			break
		}
		if err != nil {
			return host.GuidedRefusal(op, err)
		}
		m.noteReply(w, op, args, r.Reply)
		if r.Held && w.Host.Remote() {
			m.watch(w.Actor, true) // a wait is held: it is read soon
		}
		return host.Encode(r, nil)
	case engine.OpShell:
		ask, plain := host.AskedShell(args)
		key, err := ask.Approved(func(key string) (bool, error) {
			_, ok, err := m.d.Store.Approval(ctx, call.Session.ID, key)
			return ok, err
		})
		if err != nil {
			return engine.Encode(engine.Refusal(err))
		}
		c.Approved = key
		r, err := p.Operate(ctx, w, c, op, plain, nil)
		if err != nil {
			if r, err = engine.Refusal(err); err != nil {
				return nil, err
			}
		}
		m.noteReply(w, op, plain, r)
		return engine.Encode(ask.Confirmation(host.Guide(op, r)), nil)
	case engine.OpPush:
		// the open refused this policy; a push never carries a token past
		// commands under no sandbox whatever the row says. A host's
		// commands run under its daemon's confinement, not this node's.
		if !w.Host.Remote() {
			if err := unconfined(PolicyOf(w)); err != nil {
				return host.GuidedRefusal(op, err)
			}
			if err := nodeUnconfined(m.d.Sandbox, PolicyOf(w)); err != nil {
				return host.GuidedRefusal(op, err)
			}
		}
	}
	var cred *GitCredential
	if op == engine.OpPush && w.Host.Remote() {
		// a host has no engine of this node's to resolve the repository's
		// credential: the module does, here, and the call carries it
		var err error
		if cred, err = m.pushCredential(ctx, w); err != nil {
			return host.GuidedRefusal(op, err)
		}
	}
	r, err := p.Operate(ctx, w, c, op, args, cred)
	if err != nil {
		return host.GuidedRefusal(op, err)
	}
	if op == engine.OpProcess {
		m.noteReply(w, op, args, r)
	}
	r = host.Guide(op, r)
	if op == engine.OpStatus {
		r = w.LeftOut.onStatus(r)
		r = m.unsavedOnStatus(w, r)
	}
	return engine.Encode(r, nil)
}

// placeRunner is a workspace as the waits see it: its place's operations.
type placeRunner struct {
	p place
	w Workspace
}

func (r placeRunner) Do(ctx context.Context, call engine.Call, op string, args json.RawMessage) (engine.Reply, error) {
	return r.p.Operate(ctx, r.w, call, op, args, nil)
}

func (r placeRunner) Policy() engine.Policy { return PolicyOf(r.w).Engine() }

func (r placeRunner) Processes(ctx context.Context) ([]engine.ProcessView, error) {
	return r.p.ProcessTable(ctx, r.w)
}

func (r placeRunner) EventsAfter(ctx context.Context, from engine.Cursor, limit int) (engine.EventRead, error) {
	return r.p.Events(ctx, r.w, from, limit)
}

// ---- the lifecycle ----------------------------------------------------------------------------

func (m *Module) openMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in OpenInput
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	w, err := m.Open(ctx, call.Session, call.Actor, in)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	r, err := m.opened(ctx, w)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	return engine.Encode(r, nil)
}

// opened is the reply of an open (or a re-open): where the workspace
// stands, its place's word (engine.Standing) beside its row's.
func (m *Module) opened(ctx context.Context, w Workspace) (engine.Reply, error) {
	if w.Host.Remote() && w.Host.State != HostOpen {
		return m.hostPending(w), nil
	}
	st, err := m.placeOf(w).Standing(ctx, w)
	if err != nil {
		return engine.Reply{}, err
	}
	p := PolicyOf(w)
	result := map[string]any{"repo": w.Alias, "local": w.Local != "", "branch": w.Branch, "base": w.Base, "head": st.Head, "dirty": st.Dirty,
		"text": fmt.Sprintf("workspace open on %s at %s", w.Branch, short(st.Head))}
	if p.Checkpoint != "" {
		result["checkpoint"] = p.Checkpoint
	}
	m.forkLeftOut(w, result)
	// the sandbox its commands will run under, or why none will run
	if st.SandboxError != "" {
		result["sandbox_error"] = st.SandboxError
	} else {
		result["sandbox"] = st.Sandbox
	}
	body := map[string]any{"repo": w.Alias, "local": w.Local != "", "remote": w.Remote, "branch": w.Branch, "base": w.Base, "head": st.Head}
	return engine.Reply{Result: mustJSON(result), Fact: &engine.Fact{Kind: engine.FactOpen, Body: mustJSON(body)},
		State: engine.StateDelta{Repo: w.Alias, Local: w.Local != "", Branch: w.Branch, Head: st.Head, Dirty: engine.Yes(st.Dirty), Checkpoint: p.Checkpoint}}, nil
}

// forkLeftOut says in a fork's open reply what its origin's last checkpoint
// left out when it was forked: those protected paths stayed in the origin's
// tree and the fork's tree never had them (docs/2026-11-09-design-coding-tools.md §4).
// The fork's own row keeps the set (SessionForkedAs), fixed at the fork;
// its own checkpoint replaces it.
func (m *Module) forkLeftOut(w Workspace, result map[string]any) {
	if w.Origin == "" || !w.LeftOut.Any() || !w.LeftOut.Inherited {
		return
	}
	l := w.LeftOut
	result["left_out"] = l.Names
	result["left_out_total"] = l.Total
	text, _ := result["text"].(string)
	result["text"] = text + "\n" + "this workspace is a fork: " + l.forkNote()
}

// closeArgs reads a close's reason from its args ("": the workspace
// ended).
func closeArgs(args json.RawMessage) string {
	var in struct {
		Reason string `json:"reason"`
	}
	_ = engine.DecodeArgs(args, &in)
	if in.Reason == "" {
		in.Reason = "the workspace ended"
	}
	return in.Reason
}

// neverOpenedReply is the reply of a close of a workspace with no row.
func neverOpenedReply() engine.Reply {
	return engine.Reply{Result: mustJSON(map[string]any{"text": "the workspace was never opened"})}
}

// closedReply is the reply of a close: its reason and, when the tree was
// dirty, the final checkpoint's commit, and what that checkpoint left out
// (the fact recorded on coding.close and on the row).
func closedReply(reason, checkpoint string, left LeftOut) engine.Reply {
	body := map[string]any{"reason": reason}
	if checkpoint != "" {
		body["checkpoint"] = checkpoint
	}
	left.into(body)
	st := engine.StateDelta{}
	if checkpoint != "" {
		st.Head, st.Dirty = checkpoint, engine.Yes(false)
	}
	return engine.Reply{Result: mustJSON(body), Fact: &engine.Fact{Kind: engine.FactClose, Body: mustJSON(body)}, State: st}
}

// savedClose says in a close's reply and fact what became of the work on the
// workspace's host: saved (the branch on the remote at the head the daemon
// names), saved but for what a save never carries, or not saved, with why
// and what became of the host (remote_save.go). A close that is not whole
// says unsaved, which the actor logs; it repeats the sentence, never
// rewords it. The paths a save left out are the row's left_out, as a
// checkpoint's are.
func (m *Module) savedClose(w Workspace, r engine.Reply, s *hostSave) engine.Reply {
	var body map[string]any
	if json.Unmarshal(r.Result, &body) != nil || body == nil {
		return r
	}
	text := m.savedText(w, s)
	if s.Asked && s.Err == nil {
		body["branch"], body["head"] = s.Result.Branch, s.Result.Head
		body["saved"] = s.Clean()
		if s.Result.ChangedDuring > 0 {
			body["changed_during"] = s.Result.ChangedDuring
		}
	}
	if !s.Clean() {
		body["unsaved"] = true
	}
	body["text"] = text
	r.Result = mustJSON(body)
	if r.Fact != nil {
		fb := map[string]any{}
		_ = json.Unmarshal(r.Fact.Body, &fb)
		for _, k := range []string{"unsaved", "saved", "branch", "head", "changed_during"} {
			if v, ok := body[k]; ok {
				fb[k] = v
			}
		}
		fb["text"] = body["text"]
		r.Fact = &engine.Fact{Kind: r.Fact.Kind, Body: mustJSON(fb)}
	}
	return r
}

func (m *Module) closeMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	reason := closeArgs(args)
	if _, err := m.rowOf(ctx, call.Actor); domain.HasCode(err, CodeWorkspaceNotFound) {
		return engine.Encode(neverOpenedReply(), nil)
	}
	c, err := m.closeAs(ctx, call.Actor, reason)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	var left LeftOut
	var row Workspace
	remote := false
	if w, err := m.rowOf(ctx, call.Actor); err == nil {
		left, remote, row = w.LeftOut, w.Host.Remote(), w
	}
	h := c.Head
	if remote {
		// the head a host's save pushed is not a checkpoint of the node's
		h = ""
	}
	r := closedReply(reason, h, left)
	if remote {
		s := c.Save
		if s == nil {
			// a workspace closed already: what its close did is what its row remembers
			if s = wholeSave(row); s == nil {
				s = &hostSave{Why: "the workspace was closed before, with its host's work not saved whole"}
			}
		}
		r = m.savedClose(row, r, s)
	}
	return engine.Encode(r, nil)
}

// checkpointArgs reads a checkpoint's reason ("": the end of a turn) and
// the head a fork opens at from its args.
func checkpointArgs(args json.RawMessage) (reason, at string) {
	var in struct {
		Reason string `json:"reason"`
		At     string `json:"at"`
	}
	_ = engine.DecodeArgs(args, &in)
	if in.Reason == "" {
		in.Reason = "the end of a turn"
	}
	return in.Reason, in.At
}

func (m *Module) checkpointMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	reason, at := checkpointArgs(args)
	w, err := m.Ready(ctx, call.Actor, at)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	p := m.placeOf(w)
	if err := p.Reach(ctx, w); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	raw, err := p.Checkpoint(ctx, w, reason)
	if err != nil {
		return nil, err
	}
	if err := m.followHead(ctx, w, raw); err != nil {
		return raw, err
	}
	return hideHiddenNames(raw), m.followLeftOut(ctx, w, raw)
}

// Answerer answers a held call of an agent of the session as the coding
// service (the root's hook over the node's post): no token, the service's
// privilege is the right to answer an external hold
// (domain.Caller.MayAnswer).
type Answerer interface {
	Answer(ctx context.Context, s module.SessionRef, agent string, in domain.AnswerInput) error
}

// CodeNotAsked is an answer from a workspace the held call does not name.
const CodeNotAsked = "auth.forbidden"

// asked says the agent's held call callID is an external hold correlated
// to the workspace actor ws: the call the agent's tool sent to it.
func (m *Module) asked(ctx context.Context, session, agent, callID, ws string) (bool, error) {
	if m.d.Actors == nil {
		return false, nil
	}
	all, err := m.d.Actors.ListAgents(ctx, session)
	if err != nil {
		return false, err
	}
	for _, a := range all {
		if a.ID != agent {
			continue
		}
		held, ok := domain.HeldOf(a.State)
		if !ok {
			return false, nil
		}
		c, ok := held.Find(callID)
		return ok && c.Reason == domain.HoldExternal && c.Correlation == ws, nil
	}
	return false, nil
}

func (m *Module) askedMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Agent  string `json:"agent"`
		CallID string `json:"call_id"`
	}
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	ok, err := m.asked(ctx, call.Session.ID, in.Agent, in.CallID, call.Actor)
	if err != nil {
		return nil, err
	}
	return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{"asked": ok})}, nil)
}

func (m *Module) answerMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Agent  string          `json:"agent"`
		CallID string          `json:"call_id"`
		Result json.RawMessage `json:"result"`
		Error  *string         `json:"error"`
	}
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	if in.Agent == "" || in.CallID == "" {
		return engine.Encode(engine.Refusal(domain.Invalid("an answer names the agent and the call", domain.FieldDetail("call_id", "required", "the asking call"))))
	}
	if m.d.Answer == nil {
		return engine.Encode(engine.Refusal(domain.New("unavailable.coding_answer", "this node cannot answer a held call from a workspace").WithRetryable(false)))
	}
	ok, err := m.asked(ctx, call.Session.ID, in.Agent, in.CallID, call.Actor)
	if err != nil {
		return nil, err
	}
	if !ok {
		// another workspace's call, or none waiting: nothing is posted
		return engine.Encode(engine.Refusal(domain.New(CodeNotAsked, "this workspace was not asked: the agent holds no call "+in.CallID+" sent to it").WithRetryable(false)))
	}
	ans := domain.AnswerInput{CallID: in.CallID, Error: in.Error}
	if in.Error == nil {
		ans.Result = in.Result
		if len(ans.Result) == 0 {
			ans.Result = json.RawMessage(`{}`)
		}
	}
	err = m.d.Answer.Answer(ctx, call.Session, in.Agent, ans)
	switch {
	case domain.HasCode(err, domain.CodeNoPendingCall):
		// answered in the meantime, or the call timed out: nobody waits
		return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{"answered": false, "reason": domain.As(err).Reason})}, nil)
	case err != nil:
		return nil, err
	}
	return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{"answered": true})}, nil)
}

// Operations are the operations in the order the tools are offered: the
// engine's, and the browser after the processes.
func Operations() []string {
	var out []string
	for _, op := range engine.Operations() {
		out = append(out, op)
		if op == engine.OpProcess {
			out = append(out, OpBrowser)
		}
	}
	return out
}

// hostMethod answers a host notice ({host, generation, notice} from
// HostNoticeKind's message): what the actor learns of its host. It reads the
// row and says what is true of it now, so it is idempotent: a notice for a
// generation or a state the row has left (a duplicate that arrives late, a
// ready after the host was lost, a notice of an older host) is answered stale
// with no fact and no state, and the same notice answered twice is the same
// reply, which carries the notice's id for the actor to tell a repeat by.
func (m *Module) hostMethod(ctx context.Context, call module.CallInfo, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Host       string `json:"host"`
		Generation int    `json:"generation"`
		Notice     string `json:"notice"`
	}
	if err := engine.DecodeArgs(args, &in); err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	w, err := m.rowOf(ctx, call.Actor)
	if err != nil {
		return engine.Encode(engine.Refusal(err))
	}
	stale := func(why string) (json.RawMessage, error) {
		return engine.Encode(engine.Reply{Result: mustJSON(map[string]any{"stale": true, "notice": in.Notice, "host": string(w.Host.State), "text": why})}, nil)
	}
	switch {
	case !w.Host.Remote():
		return stale("this workspace has no host")
	case in.Generation != w.Host.Generation:
		return stale("the notice is of another host of this workspace")
	case in.Host != noticeState(w.Host.State):
		return stale("the host is " + string(w.Host.State) + " now, not " + in.Host)
	}
	var r engine.Reply
	switch w.Host.State {
	case HostOpen:
		if r, err = m.opened(ctx, w); err != nil {
			return engine.Encode(engine.Refusal(err))
		}
		if w.Host.Reason == hostRebuiltReason || w.Host.Reason == hostUnkeptRebuiltReason || w.Host.Reason == hostUnkeptRebuiltForcedReason {
			r = m.rebuilt(ctx, w, r)
		}
	case HostLost:
		r = m.hostPending(w)
	case HostStopped:
		// a start that did not come up, told as lost
		if in.Host != string(HostLost) {
			return stale("the host is stopped now, not " + in.Host)
		}
		r = m.hostPending(w)
	default:
		return stale("the host is " + string(w.Host.State))
	}
	var res map[string]any
	if json.Unmarshal(r.Result, &res) == nil && res != nil {
		res["notice"] = in.Notice
		r.Result = mustJSON(res)
	}
	return engine.Encode(r, nil)
}

// globHint is what a reply says when a path the agent gave has glob
// characters: the engine takes a path literally (a pattern matches nothing),
// so a diff of it is "no changes" and a commit of it a pathspec refusal.
const globHint = "a path is literal here, not a pattern: * ? [ in it match nothing"

// pathNote adds globHint to the reply of a diff of a path with glob
// characters that found no changes, and to the refusal of a commit of paths
// of which one has them; every other reply is as it was.
func pathNote(op string, args, raw json.RawMessage) json.RawMessage {
	var in struct {
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
	}
	if (op != engine.OpDiff && op != engine.OpCommit) || json.Unmarshal(args, &in) != nil {
		return raw
	}
	globby := func(p string) bool { return strings.ContainsAny(p, "*?[") }
	var r engine.Reply
	if json.Unmarshal(raw, &r) != nil {
		return raw
	}
	switch {
	case op == engine.OpDiff && globby(in.Path) && r.Error == nil:
		var res map[string]json.RawMessage
		var text string
		if json.Unmarshal(r.Result, &res) != nil || json.Unmarshal(res["text"], &text) != nil || text != "no changes" {
			return raw
		}
		res["text"] = mustJSON(text + " (" + globHint + ")")
		r.Result = mustJSON(res)
	case op == engine.OpCommit && r.Error != nil && slices.ContainsFunc(in.Paths, globby):
		r.Error.Reason += " (" + globHint + ")"
	default:
		return raw
	}
	out, err := engine.Encode(r, nil)
	if err != nil {
		return raw
	}
	return out
}
