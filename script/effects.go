package script

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
)

// effects collects what hooks and tool handlers stage during a step and
// renders it as the step (domain.Step). One collector per step.
type effects struct {
	a    *activation
	name string // the agent's definition name

	entries []json.RawMessage
	// sends is everything the step sends, in the order staged (domain.Send):
	// replies and emits, sends, wakes, spawns, terminates, published facts.
	sends []domain.Send
	// labels is the session label changes.
	labels map[string]string
	// withdraw is the pending messages the step takes back (Step.Withdraw):
	// the loop's stale wakes, and what ctx.withdraw names.
	withdraw []string
	// timers are the ids of the sends to itself the step staged through
	// ctx.send and ctx.wake (withdraw.go): kept in its state as pending
	// (domain.AgentState.Timers) for a later ctx.withdraw; unsent the ones a
	// ctx.withdraw of the same step took out of sends.
	timers []string
	unsent []domain.Send
	// subscriptions are the bindings the step makes (ctx.subscribe, actor.go).
	subscriptions []domain.Binding
	// actor is set for an actor() definition (actor.go): no transcript is
	// journaled for what it emits, and its sends are checked against the
	// addresses it holds where it makes them.
	actor bool
	cost  domain.Meter // what the step's calls add to the meter: the loop's when the host journals the run itself, a hook's or module's ctx.cost, ctx.llm.text
	// costMu guards cost on its own, separate from the activation's a.mu
	// (which a synchronous host call like ModuleHost.Cost may already hold,
	// via enter(): reusing it would deadlock a non-reentrant mutex). An
	// async module op reports off that goroutine, so this still needs one.
	costMu sync.Mutex
	// costNotes name what addExtCost counted (domain.CostCallNote), under
	// costMu as cost is; the step's notes carry them (output).
	costNotes []domain.Note
	// inCalls are the recorded calls (ctx.call) whose fn runs now, by
	// name, their labels ("<name>#<n>") in the order they began (replay);
	// callCosts what a module method reported from inside one, by label
	// (CallInfo.Cost), committed with its record (record) so a resumed
	// turn that reads the result back never reports it again. Under costMu.
	inCalls   map[string][]string
	callCosts map[string][]domain.CostCall
	state     json.RawMessage
	// projection is what an actor's receive returned to show of itself
	// (an agent's is built from its state, output); notes are the step's
	// typed records (the loop's notes, Step.Notes).
	projection json.RawMessage
	notes      []domain.Note
	closing    bool // terminate() on self
	replied    bool
	// replyStreamed is set when the loop runner already streamed its reply
	// through Deltas, so the emit that follows must not stream it again.
	replyStreamed bool
	// loopRan says the loop runner journaled this step's batch and its own
	// output; loopReply is the reply it journaled, so the emit that follows
	// journals nothing unless a hook changed the text.
	loopRan   bool
	loopReply string
	// loopErr is the model failure the loop ended with when the bundle has
	// an onModelFailure hook: the hook may answer instead; if it does not,
	// this is the step's error.
	loopErr error
	// inbox is the inbox control a verb or an operator's write staged this
	// step (inboxStaged; nil: it accepts everyone), and inboxBy who made
	// the last change (inbox.go).
	inbox       *domain.InboxState
	inboxStaged bool
	inboxBy     string
	// inboxCounted says the step counted refused messages on the control
	// (domain.KindInboxRefused): its state is written though the control
	// did not change.
	inboxCounted bool
	// shown is what a shipped behavior staged to show beside the actor's
	// status this step (domain.AgentState.Shown; a nil value removes its
	// key), applied at the output (shownOutput).
	shown map[string]json.RawMessage
	// handed are the sends a tool call staged that ride its checkpoint
	// (attempt.go take): no longer the step's to commit, still the step's
	// to read (allSends).
	handed []domain.Send
}

func newEffects(a *activation, name string) *effects { return &effects{a: a, name: name} }

// addExtCost counts one ctx.cost report made outside a tool call (§1
// "Extension cost"): a hook's, or ModuleHost.Cost; it joins the tool
// counters (domain.ToolMeter), a non-model cost. Safe from any goroutine,
// synchronous or not (costMu, not a.mu: see its doc).
func (e *effects) addExtCost(name string, cost domain.Cost) {
	e.addExtCostCall(domain.CostCall{Name: name, Cost: cost})
}

// addExtCostCall is addExtCost of a whole record (its duration kept).
func (e *effects) addExtCostCall(c domain.CostCall) {
	e.costMu.Lock()
	defer e.costMu.Unlock()
	e.addExtCostLocked(c)
}

func (e *effects) addExtCostLocked(c domain.CostCall) {
	c.Kind = domain.CostKindExt
	e.cost = e.cost.Plus(domain.ToolMeter(c.Cost))
	// named on the step's calls, as a tool call is (domain.StepCallsOf)
	e.costNotes = append(e.costNotes, domain.CostCallNote(c))
}

// beginCall notes that the recorded call name, labelled label, runs its fn
// now (it was not found on the record).
func (e *effects) beginCall(name, label string) {
	if label == "" {
		return
	}
	e.costMu.Lock()
	defer e.costMu.Unlock()
	if e.inCalls == nil {
		e.inCalls = map[string][]string{}
	}
	e.inCalls[name] = append(e.inCalls[name], label)
}

// holdCallCost keeps a module method's cost for the recorded call label
// whose fn made it; false when no such call runs (the cost is then the
// step's).
func (e *effects) holdCallCost(label string, c domain.CostCall) bool {
	if label == "" {
		return false
	}
	e.costMu.Lock()
	defer e.costMu.Unlock()
	for _, ls := range e.inCalls {
		for _, l := range ls {
			if l != label {
				continue
			}
			if e.callCosts == nil {
				e.callCosts = map[string][]domain.CostCall{}
			}
			c.Kind = domain.CostKindExt
			e.callCosts[label] = append(e.callCosts[label], c)
			return true
		}
	}
	return false
}

// endCall is what the recorded call name, the first of that name still
// running, reported from inside its fn: what its record commits (the
// meter it adds, the records naming each cost). Two calls of one name
// running at once (Promise.all) end in the order they began; their costs
// are each committed once whichever record carries them.
func (e *effects) endCall(name string) (domain.Meter, []domain.Note) {
	e.costMu.Lock()
	defer e.costMu.Unlock()
	ls := e.inCalls[name]
	if len(ls) == 0 {
		return nil, nil
	}
	label := ls[0]
	if len(ls) == 1 {
		delete(e.inCalls, name)
	} else {
		e.inCalls[name] = ls[1:]
	}
	var m domain.Meter
	var notes []domain.Note
	for _, c := range e.callCosts[label] {
		m = m.Plus(domain.ToolMeter(c.Cost))
		notes = append(notes, domain.CostCallNote(c))
	}
	delete(e.callCosts, label)
	return m, notes
}

// strandedCosts moves what a recorded call's fn reported, when the call
// never recorded (its fn threw), onto the step: it ran, so it is spent.
func (e *effects) strandedCosts() {
	e.costMu.Lock()
	defer e.costMu.Unlock()
	labels := make([]string, 0, len(e.callCosts))
	for l := range e.callCosts {
		labels = append(labels, l)
	}
	slices.Sort(labels)
	for _, l := range labels {
		for _, c := range e.callCosts[l] {
			e.addExtCostLocked(c)
		}
	}
	e.callCosts, e.inCalls = nil, nil
}

// addMeter adds to the step's meter; same locking as addExtCost.
func (e *effects) addMeter(m domain.Meter) {
	e.costMu.Lock()
	defer e.costMu.Unlock()
	e.cost = e.cost.Plus(m)
}

// absorb takes what the loop's tools staged into this step, in the order
// the loop sent it. Its audit is logged: the denials among it (§10.3) are
// the loop's own notes already, in the steps where they happened (defect
// pass P3). The loop's state is layered on
// the step's as it stands (layerState): a tool's hook may have set the
// bundle's keys while the loop ran from start.
func (e *effects) absorb(res LoopResult, start json.RawMessage) {
	e.sends = append(e.sends, res.Send...)
	e.withdraw = append(e.withdraw, res.Withdraw...)
	e.notes = append(e.notes, res.Notes...)
	for k, v := range res.Labels {
		e.label(k, v)
	}
	if res.State != nil {
		e.state = layerState(start, e.a.currentState(), res.State)
	}
	log := e.a.app.loader.opts.Log
	for _, raw := range res.Audit {
		var head struct {
			Event string `json:"event"`
		}
		_ = json.Unmarshal(raw, &head)
		if log != nil {
			log.InfoContext(e.a.ctx, "loop audit", slog.String("event", head.Event), slog.String("audit", string(raw)))
		}
	}
}

// layerState is the loop's result state laid over current: the top-level
// keys the loop changed from start (the state it ran from) take its value,
// or leave when it dropped them; every other key stays as current has it, so
// what a tool's hook staged while the loop ran (setState) is not lost to
// the loop's own change of its state (the agent's key, a module's).
func layerState(start, current, result json.RawMessage) json.RawMessage {
	var from, now, out map[string]json.RawMessage
	if json.Unmarshal(result, &out) != nil || json.Unmarshal(current, &now) != nil || now == nil {
		return result
	}
	if len(bytes.TrimSpace(start)) > 0 && json.Unmarshal(start, &from) != nil {
		return result
	}
	for k, v := range out {
		if old, ok := from[k]; !ok || !sameJSON(old, v) {
			now[k] = v
		}
	}
	for k := range from {
		if _, ok := out[k]; !ok {
			delete(now, k)
		}
	}
	raw, err := json.Marshal(now)
	if err != nil {
		return result
	}
	return raw
}

// sameJSON says a and b are the same JSON text, compacted.
func sameJSON(a, b json.RawMessage) bool {
	var ca, cb bytes.Buffer
	if json.Compact(&ca, a) != nil || json.Compact(&cb, b) != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}

// publish stages a published fact (a ledger event) with the step.
// One of the loop's own kinds (a model failure, a guardrail's or the
// budget's notice, a compaction, an extraction) is the agent's note, and
// emitted too when something outside must hear it (domain.LoopEntries).
func (e *effects) publish(ev domain.LedgerEventInput) {
	notes, sends := domain.LoopEntries([]domain.LedgerEventInput{ev})
	e.sends = append(e.sends, sends...)
	e.notes = append(e.notes, notes...)
}

// reset starts a new step; staged effects of the previous step were
// committed by the runtime.
func (e *effects) reset() {
	e.entries, e.sends, e.labels, e.cost, e.subscriptions = nil, nil, nil, nil, nil
	e.costNotes = nil
	e.costMu.Lock()
	e.inCalls, e.callCosts = nil, nil
	e.costMu.Unlock()
	e.state, e.closing, e.replied, e.replyStreamed = nil, false, false, false
	e.projection, e.notes = nil, nil
	e.loopRan, e.loopReply, e.loopErr = false, "", nil
	e.inbox, e.inboxStaged, e.inboxBy, e.inboxCounted = nil, false, "", false
	e.shown = nil
	e.handed = nil
}

func (e *effects) now() time.Time { return e.a.app.loader.opts.Clock.Now() }
func (e *effects) newID() string  { return e.a.app.loader.opts.IDs.NewID() }

// placedID is a new id of the session's (a child's, a subscription's): it
// carries the session's placement (domain.PlacedID).
func (e *effects) placedID() string {
	return domain.PlacedIDs(e.a.app.loader.opts.IDs, e.a.tc.Session.ID).NewID()
}

func (e *effects) entry(fields map[string]any) {
	raw, _ := json.Marshal(fields)
	e.entries = append(e.entries, raw)
}

// apply stages one effect. The payload shapes are the host protocol's (see
// vm.go and sdk/src/runtime.ts). The result is what the JS side receives.
func (e *effects) apply(kind string, payload json.RawMessage) (json.RawMessage, error) {
	if !slices.Contains(EffectKinds(), kind) {
		return nil, refuseEffect(kind)
	}
	empty := json.RawMessage(`{}`)
	switch kind {
	case "emit":
		var in struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
			// For is one participant the entry is for (ctx.emit(type, body,
			// { for }), an actor's or an agent's): a participant id; ForRole
			// every participant holding the role ({ for: { role } }); Nobody
			// no participant (a relay's report, sdk/src/relay.ts: only the
			// bindings that watch the outbox receive it). One at most.
			For     string `json:"for"`
			ForRole string `json:"for_role"`
			Nobody  bool   `json:"nobody"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("emit: %w", err)
		}
		if in.Kind == "" {
			return nil, fmt.Errorf("emit: kind is required")
		}
		audience := domain.ForAll
		switch {
		case (in.For != "" && in.ForRole != "") || (in.Nobody && (in.For != "" || in.ForRole != "")):
			return nil, fmt.Errorf("emit: the entry is for one participant, one role or nobody, not two of them")
		case in.For == emitForEveryone:
			// every participant, said out loud: what a bound actor needs to
			// speak to the room (domain.ForEveryone)
			audience = domain.ForEveryone
		case in.For != "":
			audience = domain.ForParticipant(in.For)
		case in.ForRole != "":
			audience = domain.ForRole(in.ForRole)
		case in.Nobody:
			audience = domain.ForNone
		case e.a.app.Manifest.Agents[e.name].Relay:
			// a relay's audiences are declared (each kind's, its audience
			// hook's): one that names none is everyone by declaration, and
			// the principal's default never narrows it
			// (docs/2026-11-10-design-connections.md §10, N1)
			audience = domain.ForEveryone
		}
		n := len(e.sends)
		if err := e.emit(in.Kind, orNull(in.Payload)); err != nil {
			return nil, err
		}
		if audience != domain.ForAll {
			for i := n; i < len(e.sends); i++ {
				if e.sends[i].To.IsOutside() {
					e.sends[i].For = audience
				}
			}
		}
		return empty, nil
	case "heard":
		// An agent that others listen to emits what it heard
		// (docs/2026-10-04-design-agent.md 3d): one inbound message, as a heard entry
		// for no participant (sdk/src/runtime.ts receive).
		var in domain.HeardBody
		if err := json.Unmarshal(payload, &in); err != nil || in.Type == "" {
			return nil, fmt.Errorf("heard: {type, from, sender, body} with a type is required")
		}
		in.Body = orNull(in.Body)
		body, err := json.Marshal(in)
		if err != nil {
			return nil, fmt.Errorf("heard: %w", err)
		}
		e.sends = append(e.sends, domain.Send{To: domain.ToNoOne, Type: domain.TypeHeard, Body: body})
		return empty, nil
	case "replay":
		return e.replay(payload)
	case "subscribe":
		return e.subscribe(payload)
	case "toolCost":
		var in struct {
			Micros *int64 `json:"micros"`
			Name   string `json:"name"`
			Source string `json:"source"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || in.Micros == nil {
			return nil, fmt.Errorf("toolCost: micros (a whole number of micro-dollars) is required")
		}
		if *in.Micros < 0 {
			return nil, fmt.Errorf("toolCost: micros must be 0 or more")
		}
		// ctx.cost inside a tool call lands on the call whose async scope the
		// handler runs in, however its awaits interleave with other
		// handlers' (unchanged: it still attributes to the call, by the
		// call's own name). Outside a tool call (a hook) it has no call to
		// land on, so it is its own ext record on the step (§1 "Extension
		// cost"), named by the caller, or generically otherwise.
		if sc := e.a.scope; sc != nil {
			sc.add(*in.Micros)
		} else {
			name := in.Name
			if name == "" {
				name = "hook"
			}
			source := in.Source
			if source == "" {
				source = domain.CostReported
			}
			e.addExtCost(name, domain.Priced(*in.Micros, source, ""))
		}
		return empty, nil
	case "event":
		var in struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("event: %w", err)
		}
		// A tool handler's event is recorded on its call's handle and commits
		// with the checkpoint that journals the call. A hook's commits with
		// the step. Either way a bad event throws where it was recorded.
		if sc := e.a.scope; sc != nil {
			if err := sc.call.RecordEvent(in.Kind, in.Payload); err != nil {
				return nil, fmt.Errorf("event: %w", err)
			}
			return empty, nil
		}
		p, err := domain.ValidateEvent(in.Kind, in.Payload)
		if err != nil {
			return nil, fmt.Errorf("event: %w", err)
		}
		e.publish(domain.LedgerEventInput{Kind: in.Kind, Payload: p})
		return empty, nil
	case "summary":
		// The step's own one-line summary (domain.NoteSummary): a tool
		// handler's on its call's handle, committing with the checkpoint
		// that journals the call's result; a hook's or a receive's with the
		// step. Either way the step's note (domain.LoopEntries), one a step,
		// the last written winning (the commit's domain.OneSummary).
		var in struct {
			Text *string `json:"text"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || in.Text == nil {
			return nil, fmt.Errorf("summary(text): text must be a string")
		}
		body, _ := json.Marshal(map[string]string{"text": *in.Text})
		if sc := e.a.scope; sc != nil {
			if err := sc.call.RecordEvent(domain.NoteSummary, body); err != nil {
				return nil, fmt.Errorf("summary: %w", err)
			}
			return empty, nil
		}
		e.publish(domain.LedgerEventInput{Kind: domain.NoteSummary, Payload: body})
		return empty, nil
	case "hold", "callInfo", "callToken":
		// A tool call's own (model.md §7.3c): ctx.needsApproval and
		// ctx.pending's returned hold, ctx.approved, ctx.idempotencyKey,
		// ctx.completionToken().
		sc := e.a.scope
		if sc == nil {
			if kind == "callInfo" {
				return json.RawMessage(`{"approved":null,"idempotency_key":null}`), nil // in a hook: no call
			}
			return nil, fmt.Errorf("%s: only a tool handler's call is held, approved or completed", kind)
		}
		return sc.apply(kind, payload)
	case "progress":
		var in struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("progress: %w", err)
		}
		// Progress is a tool call's: what the call is doing, for whoever
		// watches now. A hook has no call to report on.
		sc := e.a.scope
		if sc == nil {
			return nil, fmt.Errorf("progress: only a tool handler reports progress")
		}
		sc.call.Progress(in.Text)
		return empty, nil
	case "extract":
		var in struct {
			Facts []domain.Fact `json:"facts"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("extract: %w", err)
		}
		if err := domain.ValidateFacts(in.Facts); err != nil {
			return nil, fmt.Errorf("extract: %w", err)
		}
		raw, err := json.Marshal(domain.MemoryExtractedPayload{AgentID: e.a.tc.Agent.ID, Facts: in.Facts})
		if err != nil {
			return nil, fmt.Errorf("extract: %w", err)
		}
		e.publish(domain.LedgerEventInput{Kind: domain.LedgerEventMemoryExtracted, Payload: raw})
		return empty, nil
	case "send":
		var in struct {
			To      string          `json:"to"`
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
			// At (an RFC 3339 instant) or In (a delay) is when it is due
			// (an actor's ctx.send(to, type, body, { at, in })).
			At string           `json:"at"`
			In *domain.Duration `json:"in"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("send: %w", err)
		}
		to := in.To
		if to == "parent" {
			if e.a.tc.Agent.ParentID == "" {
				return nil, fmt.Errorf("send: this agent has no parent")
			}
			to = e.a.tc.Agent.ParentID
		}
		if to == "" || in.Kind == "" {
			return nil, fmt.Errorf("send: to and kind are required")
		}
		// a root's name may stand for several rows (assistant[*]): one send
		// each, since a group is not an addressee (model.md §2.1)
		recipients, err := e.rootByName(to)
		if err != nil {
			return nil, fmt.Errorf("send: %w", err)
		}
		at, err := e.sendAt(in.At, in.In)
		if err != nil {
			return nil, fmt.Errorf("send: %w", err)
		}
		if e.actor {
			for _, to := range recipients {
				if err := e.mayAddress(to); err != nil {
					return nil, fmt.Errorf("send: %w", err)
				}
			}
		}
		var ids []string
		for _, to := range recipients {
			s := domain.Send{ID: e.newID(), To: domain.Address(to), Type: in.Kind, Body: orNull(in.Payload), At: at}
			// refused where it is made, as the commit would refuse it (a
			// reserved kind: undeliverable is the kernel's)
			if err := domain.CheckSendShape(s); err != nil {
				return nil, fmt.Errorf("send: %w", err)
			}
			e.sends = append(e.sends, s)
			e.ownTimer(s)
			ids = append(ids, s.ID)
		}
		return handleJSON(ids), nil
	case "spawn":
		var in struct {
			Template string          `json:"template"`
			Args     json.RawMessage `json:"args"`
			Name     string          `json:"name"`
			Summary  string          `json:"summary"`
			// For is who the child acts for (docs/2026-11-10-design-connections.md
			// §1): "" its parent's principal, "app", or a present
			// participant's id (domain.SpawnPrincipal).
			For string `json:"for"`
			// Addresses the child holds too (the spawn send's Grant), and
			// Wants, the types of its outbox the parent wants (its spawn
			// binding's): an actor's ctx.spawn options.
			Addresses []string `json:"addresses"`
			Wants     []string `json:"wants"`
			// Exposed makes the child speak to the clients itself: it
			// carries the http host module, its parent's (the surface the
			// parent is reached on) or an empty one (domain.IsExposed). Unset,
			// a relay is exposed (a place people talk, docs/model.md §3 "The
			// relay") and any other child is not.
			Exposed *bool `json:"expose"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("spawn: %w", err)
		}
		for _, addr := range in.Addresses {
			if err := e.mayAddress(addr); err != nil {
				return nil, fmt.Errorf("spawn: grant: %w", err)
			}
		}
		principal, err := domain.SpawnPrincipal(e.a.tc.Agent.Principal, in.For, e.a.tc.Session.Participants)
		if err != nil {
			return nil, err
		}
		child, err := e.spawn(in.Template, orNull(in.Args), in.Name, in.Summary, principal)
		if err != nil {
			return nil, err
		}
		if len(in.Addresses) > 0 || len(in.Wants) > 0 {
			sp := &e.sends[len(e.sends)-1]
			for _, addr := range in.Addresses {
				sp.Grant = append(sp.Grant, domain.Address(addr))
			}
			sp.Spawn.Agent.Granted = sp.Grant
			sp.Spawn.Report = reportTypes(in.Wants)
		}
		exposed := e.a.app.Manifest.Agents[in.Template].Relay
		if in.Exposed != nil {
			exposed = *in.Exposed
		}
		if exposed {
			// its replies are outbox replies, not reports: wanting them is
			// wanting `reply`
			sp := &e.sends[len(e.sends)-1]
			for i, w := range sp.Spawn.Report {
				if w == string(domain.KindChildReport) && slices.Contains(in.Wants, "reply") {
					sp.Spawn.Report[i] = "reply"
				}
			}
			sp.Spawn.Agent.Modules[domain.ModuleHTTP] = domain.ExposedSurface(e.a.tc.Agent)
		}
		return json.Marshal(map[string]string{"id": child.ID, "name": child.Name})
	case "wake":
		var in struct {
			In      domain.Duration `json:"in"`
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("wake: %w", err)
		}
		if in.In.D() < 0 {
			return nil, fmt.Errorf("wake: delay must not be negative")
		}
		if in.Kind == "" {
			in.Kind = string(domain.KindWake)
		}
		s := domain.Send{ID: e.newID(), To: domain.Address(e.a.tc.Agent.ID), Type: in.Kind, Body: orNull(in.Payload), At: domain.Micro(e.now().Add(in.In.D()))}
		e.sends = append(e.sends, s)
		e.ownTimer(s)
		return handleJSON([]string{s.ID}), nil
	case "withdraw":
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("withdraw: %w", err)
		}
		if in.ID == "" {
			return nil, fmt.Errorf("withdraw: name the message by the handle its send returned")
		}
		return json.Marshal(map[string]bool{"withdrawn": e.withdrawOwn(in.ID)})
	case "terminate":
		var in struct {
			Agent   string `json:"agent"`
			Subtree bool   `json:"subtree"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("terminate: %w", err)
		}
		if in.Agent != "" && in.Agent != e.a.tc.Agent.ID {
			// A child and its whole subtree, closed by the commit (§7.6): the
			// terminate is a send to the child; the store refuses a commit
			// sending it to an address the agent does not hold.
			e.sends = append(e.sends, domain.TerminateSend(in.Agent))
			return empty, nil
		}
		e.terminateSelf()
		return empty, nil
	case "endSession":
		var in struct {
			Outcome json.RawMessage `json:"outcome"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("endSession: %w", err)
		}
		if err := e.endSession(in.Outcome); err != nil {
			return nil, err
		}
		return empty, nil
	case "inbox":
		return e.inboxEffect(payload)
	case "close":
		var in struct {
			Child string `json:"child"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || in.Child == "" {
			return nil, fmt.Errorf("close: a child's address or name is required")
		}
		return e.closeChild(in.Child)
	case "setState":
		var in struct {
			State json.RawMessage `json:"state"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("setState: %w", err)
		}
		if len(in.State) == 0 || in.State[0] != '{' {
			return nil, fmt.Errorf("setState: state must be a JSON object")
		}
		// the agent implementation's own key is the host's, never the
		// bundle's: it is carried over from the state as it stands
		e.state = domain.WithAgentState(in.State, domain.AgentStateOf(e.a.currentState()))
		return empty, nil
	case "show":
		var in struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("show: %w", err)
		}
		if err := domain.CheckShownKey(in.Key, in.Value); err != nil {
			return nil, err
		}
		if e.shown == nil {
			e.shown = map[string]json.RawMessage{}
		}
		if len(in.Value) == 0 || string(in.Value) == "null" {
			e.shown[in.Key] = nil
		} else {
			e.shown[in.Key] = append(json.RawMessage(nil), in.Value...)
		}
		return empty, nil
	case "transition":
		var in struct {
			Phase string `json:"phase"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("transition: %w", err)
		}
		// the phase is the agent's own state (docs/2026-10-04-design-agent.md 3a)
		e.state = domain.UpdateAgentState(e.a.currentState(), func(s *domain.AgentState) { s.Phase = in.Phase })
		return empty, nil
	case "journalFirst":
		return e.journalFirst(payload)
	case "setLabel":
		var in struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, fmt.Errorf("setLabel: %w", err)
		}
		if err := e.setLabel(in.Key, in.Value); err != nil {
			return nil, err
		}
		return empty, nil
	}
	return nil, refuseEffect(kind) // listed and not handled: the list and the switch disagree
}

// emitForEveryone is the emit's for that names every participant.
const emitForEveryone = "everyone"

// emit is the reply path. An exposed agent's emit is an outbox event; a
// child's emit is a child_report on its own outbox, which its spawn binding
// delivers to its parent ("reply" carries the payload
// as is, anything else is wrapped as {kind, payload}). A root's emit is an
// outbox row whether or not the session declaration exposes it: a session is opened to
// talk to its entry, and exposure decides who may reach it over HTTP, not
// whether what it says is recorded. An exposed child's emit is an outbox
// row too.
func (e *effects) emit(kind string, payload json.RawMessage) error {
	a := e.a.tc.Agent
	if e.a.scope != nil {
		// The outbox is the agent's voice (model.md §6 "What a tool call
		// produces"): a hook speaks for the agent, a tool handler does not.
		return fmt.Errorf("emit: a tool returns a result, records an event (ctx.event), or reports progress (ctx.progress); only the agent speaks to clients")
	}
	if domain.ReservedOutboxKind(kind) {
		// The platform's own signals (an error, the status note, an
		// approval request, a retraction, a fallback notice) are not a
		// hook's to forge: a client must be able to trust what each means.
		// A hook may reply, record the outcome, and emit kinds of its own.
		return fmt.Errorf("emit: %q is a reserved platform outbox kind (%s)", kind, strings.Join(domain.ReservedOutboxKinds(), ", "))
	}
	if kind == "reply" {
		var p struct {
			Text    string          `json:"text"`
			Value   json.RawMessage `json:"value"`
			Interim bool            `json:"interim"`
		}
		_ = json.Unmarshal(payload, &p)
		typed := e.a.reply != nil && !p.Interim
		if typed {
			// The invariant: no final reply leaves a typed agent without a
			// value that passes its schema. The loop's check gives the model
			// its retries; this one holds every hook to the same contract
			// (ctx.answer, afterTurn's edit, a hook's own emit), whoever
			// wrote the reply.
			text, err := e.typedReply(p.Text, p.Value)
			if err != nil {
				return err
			}
			p.Text = text
			payload, _ = json.Marshal(map[string]any{"text": text, "value": p.Value})
		}
		e.replied = true
		if p.Text != "" && e.a.tc.Deltas != nil && !e.replyStreamed && !typed {
			// a typed reply is never a delta: the client gets it whole with
			// the step that commits it
			e.a.tc.Deltas.Delta(e.a.ctx, p.Text)
		}
		e.replyStreamed = false
		// The loop journaled its reply as an item; only a reply the hooks
		// changed (or wrote themselves) is the host's to journal. An
		// actor keeps no transcript.
		if !e.actor && (!e.loopRan || p.Text != e.loopReply) {
			e.entry(map[string]any{"role": "assistant", "text": p.Text})
		}
	}
	switch {
	case a.ParentID == "" || domain.IsExposed(a) || kind == domain.KindOutcome:
		// An outcome is the session's record whoever emits it (§7.5a), so it
		// is an outbox row even from a child nobody tails.
		e.sends = append(e.sends, domain.Send{To: domain.ToOutside, Type: kind, Body: payload})
	case e.actor && kind != "reply":
		// An actor child's own types stay its own on its outbox; its parent
		// names the ones it wants at spawn (ctx.spawn's wants). Its reply is
		// a report, as an agent child's is (below).
		e.sends = append(e.sends, domain.Send{To: domain.ToOutside, Type: kind, Body: payload})
	default:
		body := payload
		if kind != "reply" {
			body, _ = json.Marshal(map[string]any{"kind": kind, "payload": payload})
		}
		// the report is an entry of the child's own outbox: its spawn
		// binding delivers it to the parent (docs/2026-10-04-design-kernel.md §5)
		e.sends = append(e.sends, domain.ReportSend(body))
		// close_on_report (model.md §7.3a, SubagentTemplate.CloseOnReport):
		// the child's first report is also its terminate, the same path as
		// terminate() on self, so a one-shot template does not linger
		// `running` once it has answered.
		if cfg, err := domain.ReportOf(a); err == nil && cfg.CloseOnReport {
			e.terminateSelf()
		}
	}
	return nil
}

// typedReply checks a typed agent's final reply (activation.reply): a value
// that is a JSON object passing the schema, and the text that goes with it
// (the value's JSON when the emit gave none). The error names every
// problem the checker found, never the value.
func (e *effects) typedReply(text string, value json.RawMessage) (string, error) {
	name := e.a.name
	v := bytes.TrimSpace(value)
	if len(v) == 0 || string(v) == "null" {
		return "", fmt.Errorf("emit: agent %s declares a typed reply: a reply carries its value, an object that matches the reply's schema (ctx.answer(value), or result.value in afterTurn), not text alone", name)
	}
	if problems := jsonschema.Validate(e.a.reply.Schema, v); len(problems) > 0 {
		msgs := make([]string, len(problems))
		for i, pr := range problems {
			msgs[i] = pr.Message
		}
		return "", fmt.Errorf("emit: agent %s's reply value breaks its reply schema (%s)", name, strings.Join(msgs, "; "))
	}
	if strings.TrimSpace(text) == "" {
		var b bytes.Buffer
		if err := json.Compact(&b, v); err == nil {
			text = b.String()
		}
	}
	return text, nil
}

// terminateSelf ends the agent itself, once per step: this step commits
// closing, and a terminate it sends itself makes the closing agent
// claimable for its final turn. An agent ending itself has resolved its
// task (§7.5a).
func (e *effects) terminateSelf() {
	if e.closing {
		return
	}
	e.closing = true
	e.sends = append(e.sends, domain.Send{ID: e.newID(), To: domain.Address(e.a.tc.Agent.ID), Type: string(domain.KindTerminate),
		Body: json.RawMessage(`{"reason":"resolved"}`), At: e.now()})
}

// endSession ends the whole session from this step (model.md §7.5,
// ctx.endSession): the outcome (domain.EndSessionOutcome; none when this
// step already staged one and outcome states nothing), a terminate to every
// other live root and to each of this actor's live children (the kernel
// closes each with its subtree: domain.MayTerminate), and this actor's own
// closing. The session closes in the write that ends its last actor. Only a
// root whose definition declares it (domain.Agent.EndsSession) may; anyone
// else is refused where the call is made.
func (e *effects) endSession(outcome json.RawMessage) error {
	self := e.a.tc.Agent
	if e.a.scope != nil {
		return domain.Invalid("endSession: a tool returns a result; the agent ends its session from a hook (or the model with end_session)")
	}
	if !self.EndsSession() {
		return domain.Invalid(fmt.Sprintf("endSession: %s may not end its session: only a root whose definition declares endsSession: true may", self.Name),
			domain.FieldDetail("endsSession", "not_declared", "declare endsSession: true on the root's definition"))
	}
	o, err := domain.EndSessionOutcome(outcome)
	if err != nil {
		return err
	}
	if o.Successor != nil {
		// the partition's mode decides (once has none: docs/model.md §2.1)
		if err := domain.SuccessorAllowed(e.a.tc.Session); err != nil {
			return err
		}
	}
	staged := false
	for _, s := range e.sends {
		staged = staged || (s.To == domain.ToOutside && s.Type == domain.KindOutcome)
	}
	if !staged || (len(outcome) > 0 && string(outcome) != "null") {
		body, _ := json.Marshal(o)
		if err := e.emit(domain.KindOutcome, body); err != nil {
			return err
		}
	}
	// every other live root and child, as the commit finds them
	// (domain.EndSessionSend): a root opened after this turn read anything
	// is ended too
	e.sends = append(e.sends, domain.EndSessionSend(""))
	e.terminateSelf()
	return nil
}

// labelsConfig is the `labels` host module on an agent row: the specs the
// definition declared through .labels().
type labelsConfig struct {
	Keys map[string]domain.LabelSpec `json:"keys"`
}

// setLabel validates a label change against the agent's declared labels
// (the key must be declared and mutable, the value must pass the spec) and
// stages it for the commit.
func (e *effects) setLabel(key, value string) error {
	cfg, ok, err := domain.ModuleConfig[labelsConfig](e.a.tc.Agent.Modules, "labels")
	if err != nil {
		return fmt.Errorf("setLabel: %w", err)
	}
	spec, declared := cfg.Keys[key]
	if !ok || !declared {
		return fmt.Errorf("setLabel: label %q is not declared by this agent's .labels()", key)
	}
	if !spec.Mutable {
		return fmt.Errorf("setLabel: label %q is not mutable", key)
	}
	if ok, code, msg := spec.Check(value); !ok {
		return fmt.Errorf("setLabel: label %q: %s (%s)", key, msg, code)
	}
	e.label(key, value)
	return nil
}

// label stages one validated label change for the commit.
func (e *effects) label(key, value string) {
	if e.labels == nil {
		e.labels = map[string]string{}
	}
	e.labels[key] = value
}

// spawn stages a child of a template defined in this bundle: the row and
// its boot message, shaped like CreateSession builds roots. The id is
// generated eagerly so the parent can address the child at once. Its name
// is name, unique among the parent's children, or <template>-<n>; its
// summary is summary, or the first line of the args' task (model.md §7.3a).
func (e *effects) spawn(template string, args json.RawMessage, name, summary string, principal domain.ActorPrincipal) (domain.Agent, error) {
	def, ok := e.a.app.Manifest.Agents[template]
	if !ok {
		return domain.Agent{}, fmt.Errorf("spawn: template %q is not defined in app %s", template, e.a.app.Manifest.App)
	}
	if _, tapped := def.Modules[domain.ModuleWiretap]; tapped {
		return domain.Agent{}, fmt.Errorf("spawn: template %q has a wiretap module; mid-session subscriptions are not supported in this cut", template)
	}
	app, _, version, err := domain.ParseDefinitionURN(e.a.tc.Agent.DefinitionURN)
	if err != nil {
		return domain.Agent{}, err
	}
	name, err = domain.ChildName(e.siblings(), template, strings.TrimSpace(name))
	if err != nil {
		return domain.Agent{}, fmt.Errorf("spawn: %w", err)
	}
	summary, err = domain.TaskSummary(summary, taskOf(args))
	if err != nil {
		return domain.Agent{}, fmt.Errorf("spawn: %w", err)
	}
	modules := make(map[string]json.RawMessage, len(def.Modules))
	for k, v := range def.Modules {
		modules[k] = append(json.RawMessage(nil), v...)
	}
	now := e.now()
	state := json.RawMessage(`{}`)
	if len(def.InitialState) > 0 {
		state = append(json.RawMessage(nil), def.InitialState...)
	}
	if !def.IsActor() && summary != "" {
		// an agent child's summary is its own state (an actor's state is
		// the bundle's alone)
		state = domain.UpdateAgentState(state, func(s *domain.AgentState) { s.Summary = summary })
	}
	child := domain.Agent{
		ID: e.placedID(), SessionID: e.a.tc.Session.ID, ParentID: e.a.tc.Agent.ID,
		DefinitionURN: domain.DefinitionURN(app, template, version), Modules: modules,
		Status: domain.AgentInitializing, State: state, CreatedAt: now, Name: name,
		Principal: principal,
	}
	if !def.IsActor() {
		// a read shows an agent child's summary from the spawn on: its
		// projection (an actor child's is its behavior's to return)
		child.Projection = domain.ProjectAgent(state)
	}
	// The settings' lifetime the session pinned for this template wins over
	// the bundle's module, as it does for roots at creation.
	if err := sessionParams(e.a.tc.Session).StampLifetime(template, child.Modules); err != nil {
		return domain.Agent{}, fmt.Errorf("spawn: %w", err)
	}
	life, err := domain.LifetimeOf(child)
	if err != nil {
		return domain.Agent{}, fmt.Errorf("spawn: %w", err)
	}
	child.MaxLifetimeAt = domain.Micro(now.Add(life.Max.D()))
	child.Idle = domain.ChildLifetime(life).Idle
	// the caps the session pinned for its definition (agents.<name>.caps),
	// as a root of it takes them at creation
	child.Caps = sessionParams(e.a.tc.Session).CapsFor(template)
	var grant []domain.Address
	if sub, ok, err := domain.SubagentsOf(e.a.tc.Agent); err == nil && ok {
		if group := sub.PeersOf(template); group != "" {
			grant = []domain.Address{domain.PeersAddress(group)} // the parent's grant (§7.3b)
		}
	}
	child.Granted = grant
	sp := domain.SpawnSend(child, domain.Message{ID: e.newID(), Kind: domain.KindBoot, Payload: args, DeliverAt: now})
	sp.Grant = grant
	e.sends = append(e.sends, sp)
	return child, nil
}

// closeChild stages the close of one of this actor's children and its
// subtree (an actor's ctx.close; the agent's close tool takes the same
// path, loop/subagents.go): a terminate sent to the child, committed with
// the step. child is its address or its name, among the store's rows and
// this step's spawns (siblings). A child already closed, or already closed
// by this step, is no error and stages nothing; anything else is refused
// where the close is made.
func (e *effects) closeChild(child string) (json.RawMessage, error) {
	self := e.a.tc.Agent
	for _, c := range e.siblings() {
		if c.ID != child && c.Name != child {
			continue
		}
		if c.Status == domain.AgentClosed {
			return json.RawMessage(`{"closed":false}`), nil
		}
		for _, s := range e.allSends() {
			if s.To == domain.Address(c.ID) && s.Type == string(domain.KindTerminate) {
				return json.RawMessage(`{"closed":false}`), nil
			}
		}
		e.sends = append(e.sends, domain.TerminateSend(c.ID))
		return json.RawMessage(`{"closed":true}`), nil
	}
	return nil, fmt.Errorf("close: %w", domain.Conflict(domain.CodeNotAddressable,
		fmt.Sprintf("%s is not a child of %s: an actor closes only the children it spawned", child, self.ID)).WithRetryable(false))
}

// siblings is every child of this agent so far: the store's rows (with
// Options.Agents) and this step's own spawns.
func (e *effects) siblings() []domain.Agent {
	var out []domain.Agent
	if r := e.a.app.loader.opts.Agents; r != nil {
		rows, err := r.ListAgents(e.a.ctx, e.a.tc.Session.ID)
		if err != nil {
			e.a.app.loader.opts.Log.WarnContext(e.a.ctx, "spawn: list agents for a child's name", slog.Any("error", err))
		}
		for _, a := range rows {
			if a.ParentID == e.a.tc.Agent.ID {
				out = append(out, a)
			}
		}
	}
	for _, sp := range domain.SentSpawns(e.allSends()) {
		dup := false
		for _, a := range out {
			dup = dup || a.ID == string(sp.To)
		}
		if !dup {
			out = append(out, sp.Spawn.Agent)
		}
	}
	return out
}

// taskOf is the task a spawn's args carry: args.task, or args itself when
// it is a string; "" otherwise.
func taskOf(args json.RawMessage) string {
	var s string
	if json.Unmarshal(args, &s) == nil {
		return s
	}
	var obj struct {
		Task string `json:"task"`
	}
	if json.Unmarshal(args, &obj) == nil {
		return obj.Task
	}
	return ""
}

// output renders the staged effects as the step. status is the transition
// this step commits ("" = unchanged).
func (e *effects) output(status domain.AgentStatus, final bool) domain.Step {
	entries := e.entries
	if entries == nil {
		entries = []json.RawMessage{}
	}
	entriesRaw, _ := json.Marshal(entries)
	e.reported()
	e.shownOutput()
	e.inboxOutput()
	e.timersOutput()
	projection := e.projection
	if !e.actor && e.state != nil {
		// an agent shows what its state says it is doing (its status,
		// summary, phase, held calls), built from the state this step
		// commits (docs/2026-10-04-design-agent.md decision 2)
		projection = domain.ProjectAgent(e.state)
	}
	e.strandedCosts()
	notes := e.notes
	e.costMu.Lock()
	if len(e.costNotes) > 0 {
		notes = append(slices.Clone(notes), e.costNotes...)
	}
	e.costMu.Unlock()
	return domain.Step{
		Recorded: entriesRaw, Notes: notes, State: e.state, Projection: projection, Status: status, Send: e.sends,
		Labels: e.labels, Meter: e.cost, Done: final, Subscribe: e.subscriptions, Withdraw: e.withdraw,
	}
}

// reported sets an agent child's status to "reported" (model.md §7.3a)
// when the step carries its report to its parent: kept in its own state
// and emitted as a `status` entry, like set_status. An actor keeps no
// agent state.
func (e *effects) reported() {
	self := e.a.tc.Agent
	if e.actor || self.ParentID == "" {
		return
	}
	for _, s := range e.sends {
		if s.Type == string(domain.KindChildReport) && s.To == domain.ToOutside {
			st := domain.PlatformTaskStatus(domain.TaskStatusReported, e.now())
			e.state = domain.UpdateAgentState(e.a.currentState(), func(as *domain.AgentState) { as.Status = &st })
			e.sends = append(e.sends, domain.StatusSend(self.ID, st))
			return
		}
	}
}

func orEmptyObject(raw json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage(`{}`)
	}
	return append(json.RawMessage(nil), raw...)
}

func orNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`null`)
	}
	return raw
}

func timeString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// shownOutput renders what a shipped behavior staged to show (the show
// effect, domain/shown.go) into the step: the state's key, and, for an
// actor whose projection is its behavior's own, the projection, whenever
// the step commits one or changed what it shows (an agent's projection is
// built from its state, output).
func (e *effects) shownOutput() {
	if len(e.shown) > 0 {
		base := e.state
		if base == nil {
			base = e.a.currentState()
		}
		e.state = domain.UpdateAgentState(base, func(s *domain.AgentState) {
			for k, v := range e.shown {
				if v == nil {
					delete(s.Shown, k)
					continue
				}
				if s.Shown == nil {
					s.Shown = map[string]json.RawMessage{}
				}
				s.Shown[k] = v
			}
			if len(s.Shown) == 0 {
				s.Shown = nil
			}
		})
	}
	if !e.actor || (len(e.shown) == 0 && e.projection == nil) {
		return
	}
	all := map[string]json.RawMessage{}
	for k := range e.shown {
		all[k] = nil
	}
	state := e.state
	if state == nil {
		state = e.a.currentState()
	}
	for k, v := range domain.AgentStateOf(state).Shown {
		all[k] = v
	}
	base := e.projection
	if base == nil {
		base = e.a.tc.Agent.Projection
	}
	e.projection = domain.WithShown(base, all)
}
