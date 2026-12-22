package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// The Agent2Agent operations (docs/2026-11-07-design-a2a.md §5): JSON-RPC 2.0 over
// POST /v1/apps/{app}/ingress/{ingress}/roots/{root}/a2a, root an A2A
// agent's context root. The edge translates onto what it has for any
// protocol: an open through the ingress at the context root (a context is
// a session), an instance of the task root opened by a key
// (usecase.Roots.OpenInstance; a task is that instance, its id the
// actor's), a post to it, a held call's answer, the task actor's
// projection and its outbox read under the caller's membership. The task's
// state is the SDK's task behavior's, never inferred here.

// ActorSession finds the session an actor is of (usecase.ActorSession).
type ActorSession interface {
	Do(ctx context.Context, actorID string) (string, error)
}

// Defaults for the A2A waits (Deps.A2AWait, Deps.A2AFirstWait).
const (
	// DefaultA2AWait bounds how long SendMessage waits for its task to
	// reach a terminal or an interrupted state, and CancelTask for the
	// task actor's next step.
	DefaultA2AWait = 10 * time.Second
	// DefaultA2AFirstWait bounds how long a SendMessage that asks to
	// return immediately waits for the task's first transition (a task
	// the actor rejects in its first step answers rejected).
	DefaultA2AFirstWait = 2 * time.Second
	a2aMaxBody          = 1 << 20
)

// rpcCall is one JSON-RPC call through an A2A agent.
type rpcCall struct {
	s      *Server
	w      http.ResponseWriter
	r      *http.Request
	id     json.RawMessage
	app    string
	ing    string
	entry  a2aEntrance
	agent  a2a.Agent
	caller domain.Caller // the app's caller (the route's)
}

// a2aRPC answers the A2A JSON-RPC endpoint. A parse, a version or an
// operation error is a JSON-RPC error with a 200; authentication and
// authorization keep the API's envelope and its status (docs/2026-11-07-design-a2a.md §5).
func (s *Server) a2aRPC(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	// an a2a ingress has no way to hand an anonymous caller the session token
	// its open mints, so it would open a session it could never answer for
	// (K-66): refused at the door, before anything is read or made. The
	// card is another route and stays public.
	if id := domain.IdentityFrom(r.Context()); id.IsAnonymous() {
		return id.Refusal(false, "an a2a ingress requires an identified caller: A2A cannot carry an anonymous caller's session between requests")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, a2aMaxBody+1))
	if err != nil {
		return domain.Invalid("read the body", domain.FieldDetail("body", "read", err.Error()))
	}
	if len(body) > a2aMaxBody {
		writeJSON(w, http.StatusOK, a2a.Failure(nil, a2a.Errorf(a2a.CodeInvalidRequest, "the request is larger than 1 MiB")))
		return nil
	}
	req, perr := a2a.ParseRequest(body)
	if perr != nil {
		writeJSON(w, http.StatusOK, a2a.Failure(req.ID, perr))
		return nil
	}
	if verr := a2a.CheckVersion(r.Header.Get(a2a.VersionHeader), r.URL.Query().Get(a2a.VersionHeader)); verr != nil {
		writeJSON(w, http.StatusOK, a2a.Failure(req.ID, verr))
		return nil
	}
	span := trace.SpanFromContext(r.Context())
	span.SetName("arbor.ingress.a2a." + req.Method)
	span.SetAttributes(telemetry.KeyIngress.String(r.PathValue("ingress")))
	x := &rpcCall{s: s, w: w, r: r, id: req.ID, app: r.PathValue("app"), ing: r.PathValue("ingress"), caller: c}
	e, err := s.entrance(r.Context(), c, x.app, x.ing, r.PathValue("root"))
	if err != nil {
		return x.fail(err)
	}
	agent, ok := a2a.AgentAt(e.Manifest, r.PathValue("root"))
	if !ok {
		return x.fail(notAnAgent(x.app, r.PathValue("root")))
	}
	x.entry, x.agent = e, agent
	switch req.Method {
	case a2a.MethodSendMessage:
		return x.sendMessage(req.Params)
	case a2a.MethodGetTask:
		return x.getTask(req.Params)
	case a2a.MethodListTasks:
		return x.listTasks(req.Params)
	case a2a.MethodCancelTask:
		return x.cancelTask(req.Params)
	case a2a.MethodSendStreamingMessage, a2a.MethodSubscribeToTask:
		return x.stream(req.Method, req.Params)
	case a2a.MethodCreateTaskPushNotificationConfig, a2a.MethodGetTaskPushNotificationConfig,
		a2a.MethodListTaskPushNotificationConfigs, a2a.MethodDeleteTaskPushNotificationConfig:
		return x.pushConfig(req.Method, req.Params)
	case a2a.MethodGetExtendedAgentCard:
		return x.rpcError(a2a.Errorf(a2a.CodeExtendedAgentCardNotConfigured, "this agent has no extended card"))
	}
	return x.rpcError(a2a.Errorf(a2a.CodeMethodNotFound, fmt.Sprintf("method %q is not an A2A 1.0 operation", req.Method)))
}

// ok answers the call with result.
func (x *rpcCall) ok(result any) error {
	writeJSON(x.w, http.StatusOK, a2a.Result(x.id, result))
	return nil
}

// rpcError answers the call with a JSON-RPC error.
func (x *rpcCall) rpcError(e *a2a.Error) error {
	writeJSON(x.w, http.StatusOK, a2a.Failure(x.id, e))
	return nil
}

// fail answers err: authentication and authorization as the API's envelope
// (the edge writes it with its status), anything else as the binding's
// error (a2a.FromDomain).
func (x *rpcCall) fail(err error) error {
	var rpc *a2a.Error
	if errors.As(err, &rpc) {
		return x.rpcError(rpc)
	}
	if domain.HasCode(err, "auth") || domain.HasCode(err, "unavailable") {
		return err
	}
	return x.rpcError(a2a.FromDomain(err))
}

// need refuses a caller without scope (the coarse check the route's
// declaration does for one scope; an operation needs its own).
func (x *rpcCall) need(scopes ...string) error {
	id := domain.IdentityFrom(x.r.Context())
	for _, sc := range scopes {
		if !scopeAllowed(id, sc) {
			return id.Refusal(false, fmt.Sprintf("scope %q required", sc))
		}
	}
	return nil
}

func params[T any](raw json.RawMessage) (T, *a2a.Error) {
	var v T
	if len(raw) == 0 {
		return v, a2a.Errorf(a2a.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, a2a.Errorf(a2a.CodeInvalidParams, "params: "+err.Error())
	}
	return v, nil
}

// taskNotFound is the binding's error for an id that is no task the caller
// reaches.
func taskNotFound(id string) *a2a.Error {
	return a2a.Errorf(a2a.CodeTaskNotFound, fmt.Sprintf("task %q not found", id))
}

// ---- the task -----------------------------------------------------------------

// taskRef is a task as the edge found it: its session's caller, the task
// actor as the caller reads it, and the session's ledger head at that read
// (where a stream of the task begins: the events after it).
type taskRef struct {
	caller domain.Caller
	actor  domain.Agent
	record a2a.Record
	head   int64
}

// session is the caller resolved against session sid, which must be the
// app's (usecase.Callers.SessionIn, before the partition claim), came through this ingress, and be one the caller is a party to
// (or an operator's or a service's): TaskNotFound otherwise, as for an id
// that is not there.
func (x *rpcCall) session(ctx context.Context, sid string) (domain.Caller, error) {
	c, err := x.s.deps.Callers.SessionIn(ctx, x.app, sid)
	if domain.HasCode(err, "not_found") {
		return domain.Caller{}, a2a.Errorf(a2a.CodeTaskNotFound, fmt.Sprintf("context %q not found", sid))
	}
	if err != nil {
		return domain.Caller{}, err
	}
	if !c.PartyThrough(x.app, x.ing) {
		return domain.Caller{}, a2a.Errorf(a2a.CodeTaskNotFound, fmt.Sprintf("context %q not found", sid))
	}
	return c, nil
}

// readTask is the task taskID as the caller reads it: TaskNotFound for an
// id that is not an instance of the agent's task root in a session the
// caller is a party to, or for one whose context is not contextID when
// one is given.
func (x *rpcCall) readTask(ctx context.Context, taskID, contextID string) (taskRef, error) {
	sid, err := x.s.deps.ActorSession.Do(ctx, taskID)
	if domain.HasCode(err, "not_found") {
		return taskRef{}, taskNotFound(taskID)
	}
	if err != nil {
		return taskRef{}, err
	}
	if contextID != "" && contextID != sid {
		return taskRef{}, a2a.Errorf(a2a.CodeInvalidParams, fmt.Sprintf("task %q is not of context %q", taskID, contextID))
	}
	c, err := x.session(ctx, sid)
	if err != nil {
		var rpc *a2a.Error
		if errors.As(err, &rpc) {
			return taskRef{}, taskNotFound(taskID)
		}
		return taskRef{}, err
	}
	return x.reread(ctx, c, taskID)
}

// reread is the task actor taskID of c's session as c reads it now.
func (x *rpcCall) reread(ctx context.Context, c domain.Caller, taskID string) (taskRef, error) {
	res, err := x.s.deps.GetSession.Do(ctx, c)
	if err != nil {
		return taskRef{}, err
	}
	for _, a := range res.Agents {
		if a.ID != taskID {
			continue
		}
		if a.ParentID != "" || a.Template() != x.agent.Task {
			break
		}
		rec, ok := a2a.RecordOf(a.Projection)
		if !ok {
			rec = a2a.Record{State: "submitted"} // opened, not yet booted
		}
		return taskRef{caller: c, actor: a, record: rec, head: res.Head}, nil
	}
	return taskRef{}, taskNotFound(taskID)
}

// history is the task's history as the caller reads it, oldest first: what
// was posted to it and what it said (its replies, and the messages its
// transitions carry).
func (x *rpcCall) history(ctx context.Context, t taskRef) ([]a2a.HistoryItem, error) {
	var out []a2a.HistoryItem
	seen := map[string]bool{} // a retried send's repeat, which the behavior dropped
	q := usecase.ReadOutboxQuery{Agent: t.actor.ID, Limit: usecase.MaxOutboxLimit}
	for {
		res, err := x.s.deps.ReadOutbox.Do(ctx, t.caller, q)
		if err != nil {
			return nil, err
		}
		for _, e := range res.Entries {
			if e.Agent != t.actor.ID {
				continue
			}
			id := fmt.Sprintf("%s:%d", t.actor.ID, e.Pos)
			switch {
			case e.Entry == domain.OutsidePosted && e.Kind == string(domain.KindUserMsg):
				var p struct {
					Text      string          `json:"text"`
					Data      json.RawMessage `json:"data"`
					MessageID string          `json:"a2a.messageId"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				if p.MessageID != "" {
					if seen[p.MessageID] {
						continue
					}
					seen[p.MessageID] = true
					id = p.MessageID
				}
				out = append(out, a2a.HistoryItem{ID: id, User: true, Text: p.Text, Data: p.Data})
			case e.Entry == domain.OutsideEmitted && e.Kind == "reply":
				var p struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				out = append(out, a2a.HistoryItem{ID: id, Text: p.Text})
			case e.Entry == domain.OutsideEmitted && e.Kind == a2a.KindStatus:
				var p struct {
					Message *a2a.RecordMessage `json:"message"`
				}
				if json.Unmarshal(e.Payload, &p) == nil && p.Message != nil {
					var text []string
					for _, part := range p.Message.Parts {
						if part.Text != nil {
							text = append(text, *part.Text)
						}
					}
					out = append(out, a2a.HistoryItem{ID: id, Text: strings.Join(text, "\n")})
				}
			}
		}
		if !res.More {
			return out, nil
		}
		q.After = res.Next
	}
}

// wire is t on the wire, with its history cut to historyLength (nil: all).
func (x *rpcCall) wire(ctx context.Context, t taskRef, historyLength *int, artifacts bool) (a2a.Task, error) {
	var hist []a2a.HistoryItem
	if historyLength == nil || *historyLength > 0 {
		var err error
		if hist, err = x.history(ctx, t); err != nil {
			return a2a.Task{}, err
		}
	}
	task, ok := a2a.TaskOf(a2a.TaskInput{Actor: t.actor, Context: t.actor.SessionID, History: hist, HistoryLength: historyLength})
	if !ok {
		task = a2a.Task{ID: t.actor.ID, ContextID: t.actor.SessionID, Status: a2a.TaskStatus{State: a2a.StateSubmitted}}
	}
	if !artifacts {
		task.Artifacts = nil
	}
	return task, nil
}

// await rereads t until done holds of it or wait runs out, and answers the
// last read: a condition on the store, read every LedgerPoll.
func (x *rpcCall) await(ctx context.Context, t taskRef, wait time.Duration, done func(taskRef) bool) (taskRef, error) {
	deadline := x.s.deps.Clock.Now().Add(wait)
	for {
		if done(t) {
			return t, nil
		}
		if !x.s.deps.Clock.Now().Before(deadline) {
			return t, nil
		}
		select {
		case <-ctx.Done():
			return t, nil
		case <-x.s.deps.Timers.After(x.s.deps.LedgerPoll):
		}
		next, err := x.reread(ctx, t.caller, t.actor.ID)
		if err != nil {
			return t, err
		}
		t = next
	}
}

func stateOf(t taskRef) a2a.TaskState {
	task, ok := a2a.TaskOf(a2a.TaskInput{Actor: t.actor})
	if !ok {
		return a2a.StateSubmitted
	}
	return task.Status.State
}

// ---- SendMessage -----------------------------------------------------------------

// payloadOf is a message's parts as a post's payload: the text parts'
// text, the data parts' data (one, or a list), the caller's messageId
// under the behavior's key; raw and url parts are not served.
func payloadOf(m *a2a.Message) (json.RawMessage, *a2a.Error) {
	if m == nil {
		return nil, a2a.Errorf(a2a.CodeInvalidParams, "message is required")
	}
	if m.MessageID == "" {
		return nil, a2a.Errorf(a2a.CodeInvalidParams, "message.messageId is required")
	}
	if m.Role != "" && m.Role != a2a.RoleUser {
		return nil, a2a.Errorf(a2a.CodeInvalidParams, "a client's message is the user's (role ROLE_USER)")
	}
	var texts []string
	var data []json.RawMessage
	for _, p := range m.Parts {
		switch {
		case p.Text != nil:
			texts = append(texts, *p.Text)
		case len(p.Data) > 0:
			data = append(data, p.Data)
		case p.Raw != nil, p.URL != nil:
			return nil, a2a.Errorf(a2a.CodeContentTypeNotSupported, "raw and url parts are not served yet: send text or data")
		}
	}
	if len(texts) == 0 && len(data) == 0 {
		return nil, a2a.Errorf(a2a.CodeInvalidParams, "message.parts holds no text and no data")
	}
	payload := map[string]any{"text": strings.Join(texts, "\n"), a2a.MessageIDKey: m.MessageID}
	switch len(data) {
	case 0:
	case 1:
		payload["data"] = data[0]
	default:
		payload["data"] = data
	}
	raw, _ := json.Marshal(payload)
	return raw, nil
}

// keyOf is the task instance's key for a message that starts a task: the
// caller's subject and the messageId, hashed, so a retried send finds the
// instance it opened.
func keyOf(subject, messageID string) string {
	sum := sha256.Sum256([]byte(subject + "\x00" + messageID))
	return "m-" + hex.EncodeToString(sum[:12])
}

// sendTask is SendMessage's work: the task the message reached, after
// its post landed and the wait the configuration asks for.
func (x *rpcCall) sendTask(ctx context.Context, raw json.RawMessage) (taskRef, a2a.SendMessageConfiguration, error) {
	t, payload, conf, err := x.reachTask(ctx, raw)
	if err != nil {
		return taskRef{}, conf, err
	}
	if cfg := conf.TaskPushNotificationConfig; cfg != nil {
		if _, err := x.addPush(ctx, t, *cfg); err != nil {
			return taskRef{}, conf, err
		}
	}
	out, err := x.post(ctx, t, payload, conf, true)
	return out, conf, err
}

// reachTask is the task a message reaches (SendMessage's and
// SendStreamingMessage's): the task its taskId names, which must be live;
// else a new instance of the task root in the context its contextId names,
// or in one it opens; and the message as the post's payload.
func (x *rpcCall) reachTask(ctx context.Context, raw json.RawMessage) (taskRef, json.RawMessage, a2a.SendMessageConfiguration, error) {
	conf := a2a.SendMessageConfiguration{}
	p, perr := params[a2a.SendMessageRequest](raw)
	if perr != nil {
		return taskRef{}, nil, conf, perr
	}
	if p.Configuration != nil {
		conf = *p.Configuration
	}
	if err := x.need(domain.ScopeSessionsWrite); err != nil {
		return taskRef{}, nil, conf, err
	}
	payload, perr := payloadOf(p.Message)
	if perr != nil {
		return taskRef{}, nil, conf, perr
	}
	m := p.Message
	if m.TaskID != "" {
		t, err := x.readTask(ctx, m.TaskID, m.ContextID)
		if err != nil {
			return taskRef{}, nil, conf, err
		}
		if stateOf(t).Terminal() {
			return taskRef{}, nil, conf, a2a.Errorf(a2a.CodeUnsupportedOperation, fmt.Sprintf("task %s is %s: it takes no more messages", t.actor.ID, t.record.State))
		}
		return t, payload, conf, nil
	}
	var c domain.Caller
	if m.ContextID != "" {
		var err error
		if c, err = x.session(ctx, m.ContextID); err != nil {
			return taskRef{}, nil, conf, err
		}
	} else {
		if err := x.need(domain.ScopeSessionsCreate); err != nil {
			return taskRef{}, nil, conf, err
		}
		sid, err := x.open(ctx, m)
		if err != nil {
			return taskRef{}, nil, conf, err
		}
		if c, err = x.s.deps.Callers.SessionIn(ctx, x.app, sid); err != nil {
			return taskRef{}, nil, conf, err
		}
	}
	inst, err := x.s.deps.Roots.OpenInstance(ctx, c, x.agent.Task, keyOf(domain.IdentityFrom(ctx).Subject, m.MessageID))
	if err != nil {
		return taskRef{}, nil, conf, err
	}
	t, err := x.reread(ctx, c, inst.Agent.ID)
	if err != nil {
		return taskRef{}, nil, conf, err
	}
	return t, payload, conf, nil
}

// open opens a context: a session through the ingress at the context root,
// the partition and the inputs from the message's metadata
// (arbor.partition, arbor.inputs), idempotent on the caller's messageId.
func (x *rpcCall) open(ctx context.Context, m *a2a.Message) (string, error) {
	var meta struct {
		Partition string          `json:"arbor.partition"`
		Inputs    json.RawMessage `json:"arbor.inputs"`
	}
	if len(m.Metadata) > 0 {
		if err := json.Unmarshal(m.Metadata, &meta); err != nil {
			return "", a2a.Errorf(a2a.CodeInvalidParams, "message.metadata is an object")
		}
	}
	ext := usecase.A2AExternalPrefix + keyOf(domain.IdentityFrom(ctx).Subject, m.MessageID)
	res, err := x.s.deps.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: x.app, Ingress: x.ing, Root: x.agent.Context,
		Params: meta.Inputs, Partition: meta.Partition, Contract: strings.TrimSpace(x.r.Header.Get(ContractHeader))}.WithNodeExternalID(ext))
	if err != nil {
		return "", err
	}
	return res.Session.ID, nil
}

// post lands payload on task t (an answer to the held call the caller may
// answer, when the task waits on one) and waits for what the configuration
// asks: its first transition when it asks to return immediately, else a
// terminal or an interrupted state, each up to its bound.
func (x *rpcCall) post(ctx context.Context, t taskRef, payload json.RawMessage, conf a2a.SendMessageConfiguration, wait bool) (taskRef, error) {
	kind, body := domain.KindUserMsg, payload
	if call := heldFor(t); call != nil {
		kind, body = domain.KindClientEvent, answerOf(*call, payload)
	}
	before := t.actor.TurnCount
	beforeState := stateOf(t)
	// the client's messageId is the post's key (as the open's and the task
	// instance's are): a retried send stores one message
	var p struct {
		MessageID string `json:"a2a.messageId"`
	}
	_ = json.Unmarshal(payload, &p)
	var key string
	if p.MessageID != "" {
		key = keyOf(domain.IdentityFrom(ctx).Subject, p.MessageID)
	}
	res, err := x.s.deps.PostMessage.Do(ctx, t.caller, usecase.PostMessageCmd{AgentID: t.actor.ID, Kind: kind, Payload: body, TraceContext: x.s.traceContext(x.r), Key: key})
	if err != nil {
		return taskRef{}, err
	}
	if !wait {
		return t, nil
	}
	bound, done := x.s.deps.A2AWait, func(t taskRef) bool {
		s := stateOf(t)
		return t.actor.TurnCount > before && (s.Terminal() || s.Interrupted())
	}
	if conf.ReturnImmediately {
		bound, done = x.s.deps.A2AFirstWait, func(t taskRef) bool { return t.actor.TurnCount > before && stateOf(t) != beforeState }
	}
	if res.Repeated {
		// the first send's message is stored and wakes its turn once: no
		// turn follows this one, so the task as it is now answers (a
		// blocking send still waits for it to settle)
		if conf.ReturnImmediately {
			return x.reread(ctx, t.caller, t.actor.ID)
		}
		done = func(t taskRef) bool {
			s := stateOf(t)
			return s.Terminal() || s.Interrupted()
		}
	}
	out, err := x.await(ctx, t, bound, done)
	if err != nil {
		return taskRef{}, err
	}
	if !res.Repeated && out.actor.TurnCount <= before && beforeState == a2a.StateInputRequired {
		// the post landed and the actor has not stepped: the behavior's
		// move on a post's arrival (input-required → working) is the next
		// it commits; the question it answered is no longer the task's
		out.record.State, out.record.Message = "working", nil
		out.actor.Projection = domain.WithShown(out.actor.Projection, map[string]json.RawMessage{a2a.ShownKey: mustJSON(out.record)})
	}
	return out, nil
}

// heldFor is the held call task t waits on that its caller may answer:
// the one its input-required message names.
func heldFor(t taskRef) *domain.HeldCall {
	if t.record.State != "input-required" || t.record.Message == nil || t.record.Message.Call == nil {
		return nil
	}
	for _, c := range domain.AgentProjectionOf(t.actor.Projection).Held {
		if c.CallID == t.record.Message.Call.CallID && t.caller.MayAnswer(c) {
			c := c
			return &c
		}
	}
	return nil
}

// answerOf is a message as the answer to call: an approval's approved (the
// data's approved, else a yes in the text), a client call's result (the
// data, else the text).
func answerOf(call domain.HeldCall, payload json.RawMessage) json.RawMessage {
	var p struct {
		Text string          `json:"text"`
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(payload, &p)
	out := map[string]any{"subtype": domain.ClientEventCallAnswer, "call_id": call.CallID}
	if call.Reason == domain.HoldApproval {
		var d struct {
			Approved *bool `json:"approved"`
		}
		_ = json.Unmarshal(p.Data, &d)
		yes := slices.Contains([]string{"y", "yes", "ok", "approve", "approved"}, strings.ToLower(strings.TrimSpace(p.Text)))
		if d.Approved != nil {
			yes = *d.Approved
		}
		out["approved"] = yes
		if p.Text != "" {
			out["note"] = p.Text
		}
	} else if len(p.Data) > 0 {
		out["result"] = p.Data
	} else {
		out["result"] = map[string]string{"text": p.Text}
	}
	raw, _ := json.Marshal(out)
	return raw
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func (x *rpcCall) sendMessage(raw json.RawMessage) error {
	ctx := x.r.Context()
	t, conf, err := x.sendTask(ctx, raw)
	if err != nil {
		return x.fail(err)
	}
	task, err := x.wire(ctx, t, conf.HistoryLength, true)
	if err != nil {
		return x.fail(err)
	}
	return x.ok(a2a.SendMessageResponse{Task: &task})
}

// ---- GetTask, ListTasks, CancelTask -----------------------------------------------

func (x *rpcCall) getTask(raw json.RawMessage) error {
	p, perr := params[a2a.GetTaskRequest](raw)
	if perr != nil {
		return x.rpcError(perr)
	}
	ctx := x.r.Context()
	t, err := x.readTask(ctx, p.ID, "")
	if err != nil {
		return x.fail(err)
	}
	task, err := x.wire(ctx, t, p.HistoryLength, true)
	if err != nil {
		return x.fail(err)
	}
	return x.ok(task)
}

// listedTask is one task of the caller's contexts, for the listing's order.
type listedTask struct {
	ref taskRef
	at  time.Time
}

// listTasks lists the task instances of the caller's sessions through this
// ingress at the agent (one session with contextId), newest first, with a
// keyset cursor (pageToken: the last one's creation and id).
func (x *rpcCall) listTasks(raw json.RawMessage) error {
	p := a2a.ListTasksRequest{}
	if len(raw) > 0 {
		var perr *a2a.Error
		if p, perr = params[a2a.ListTasksRequest](raw); perr != nil {
			return x.rpcError(perr)
		}
	}
	ctx := x.r.Context()
	var sids []string
	if p.ContextID != "" {
		sids = []string{p.ContextID}
	} else {
		rows, err := x.s.deps.FindSessions.List(ctx, usecase.FindSessionsQuery{Mine: true,
			SessionFilter: domain.SessionFilter{App: x.app, Labels: map[string]string{domain.LabelIngress: x.ing}, Limit: 1000}})
		if err != nil {
			return x.fail(err)
		}
		for _, r := range rows {
			sids = append(sids, r.Session.ID)
		}
	}
	var all []listedTask
	for _, sid := range sids {
		c, err := x.session(ctx, sid)
		if err != nil {
			if p.ContextID != "" {
				return x.fail(err)
			}
			continue
		}
		res, err := x.s.deps.GetSession.Do(ctx, c)
		if err != nil {
			return x.fail(err)
		}
		for _, a := range res.Agents {
			if a.ParentID != "" || a.InstanceKey == "" || a.Template() != x.agent.Task {
				continue
			}
			rec, ok := a2a.RecordOf(a.Projection)
			if !ok {
				rec = a2a.Record{State: "submitted"}
			}
			all = append(all, listedTask{ref: taskRef{caller: c, actor: a, record: rec}, at: a.CreatedAt})
		}
	}
	slices.SortFunc(all, func(a, b listedTask) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return strings.Compare(b.ref.actor.ID, a.ref.actor.ID)
	})
	if p.Status != "" {
		all = slices.DeleteFunc(all, func(t listedTask) bool { return stateOf(t.ref) != p.Status })
	}
	total := len(all)
	if p.PageToken != "" {
		at, id, ok := pageTokenOf(p.PageToken)
		if !ok {
			return x.rpcError(a2a.Errorf(a2a.CodeInvalidParams, "pageToken is not one this agent gave"))
		}
		i := slices.IndexFunc(all, func(t listedTask) bool {
			return t.at.Before(at) || (t.at.Equal(at) && t.ref.actor.ID < id)
		})
		if i < 0 {
			i = len(all)
		}
		all = all[i:]
	}
	size := 50
	if p.PageSize != nil {
		if *p.PageSize < 1 || *p.PageSize > 100 {
			return x.rpcError(a2a.Errorf(a2a.CodeInvalidParams, "pageSize is 1 to 100"))
		}
		size = *p.PageSize
	}
	out := a2a.ListTasksResponse{Tasks: []a2a.Task{}, PageSize: size, TotalSize: total}
	if len(all) > size {
		last := all[size-1]
		out.NextPageToken = pageToken(last.at, last.ref.actor.ID)
		all = all[:size]
	}
	hl := p.HistoryLength
	if hl == nil {
		zero := 0
		hl = &zero
	}
	for _, t := range all {
		task, err := x.wire(ctx, t.ref, hl, p.IncludeArtifacts != nil && *p.IncludeArtifacts)
		if err != nil {
			return x.fail(err)
		}
		out.Tasks = append(out.Tasks, task)
	}
	return x.ok(out)
}

func pageToken(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func pageTokenOf(tok string) (time.Time, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return time.Time{}, "", false
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, "", false
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	return at, id, err == nil
}

// cancelTask posts the cancel client event to the task and answers the
// task after the actor's next step: canceled, or TaskNotCancelable when
// the task refused (or could not be reached in the wait).
func (x *rpcCall) cancelTask(raw json.RawMessage) error {
	p, perr := params[a2a.CancelTaskRequest](raw)
	if perr != nil {
		return x.rpcError(perr)
	}
	if err := x.need(domain.ScopeSessionsWrite); err != nil {
		return err
	}
	ctx := x.r.Context()
	t, err := x.readTask(ctx, p.ID, "")
	if err != nil {
		return x.fail(err)
	}
	if s := stateOf(t); s.Terminal() {
		return x.rpcError(a2a.Errorf(a2a.CodeTaskNotCancelable, fmt.Sprintf("task %s is %s", t.actor.ID, t.record.State)))
	}
	before := t.actor.TurnCount
	body := mustJSON(map[string]string{"subtype": "cancel", "task": t.actor.ID})
	if _, err := x.s.deps.PostMessage.Do(ctx, t.caller, usecase.PostMessageCmd{AgentID: t.actor.ID, Kind: domain.KindClientEvent, Payload: body, TraceContext: x.s.traceContext(x.r)}); err != nil {
		return x.fail(err)
	}
	t, err = x.await(ctx, t, x.s.deps.A2AWait, func(t taskRef) bool { return t.actor.TurnCount > before || stateOf(t).Terminal() })
	if err != nil {
		return x.fail(err)
	}
	if stateOf(t) != a2a.StateCanceled {
		return x.rpcError(a2a.Errorf(a2a.CodeTaskNotCancelable, fmt.Sprintf("task %s did not cancel: it is %s", t.actor.ID, t.record.State)))
	}
	task, err := x.wire(ctx, t, nil, true)
	if err != nil {
		return x.fail(err)
	}
	return x.ok(task)
}
