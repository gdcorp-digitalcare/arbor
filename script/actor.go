package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Actors (docs/2026-10-04-design-kernel.md §9, core-model "An agent is an actor"): an
// actor() definition is a function over its state and a batch. The host
// runs its receive once per turn with the whole batch, commits the state it
// leaves, and offers it the kernel's verbs (send, emit, a recorded call,
// spawn, subscribe, a label, its ledger) and nothing of the loop.
//
// Protocol (sdk/src/actorRuntime.ts):
//
//	Activation (kind "actor")
//	  .receive(messagesJSON)            -> Promise<'{"state":{...}}'>
//	host
//	  .effect("replay", {name})         -> {found, result}: a resumed turn's
//	                                       recorded call, in order
//	  .effect("subscribe", {source, types})
//	  .effect("send", {to, kind, payload, at?, in?})
//	  .effect("emit", {kind, payload, for?})
//	  .effect("spawn", {template, args, name?, summary?, addresses?, wants?})
//	  .effect("close", {child})        -> {closed}: a child (address or name) and its subtree
//	  .call("record", {name, result})   commits the result as a step
//	  .call("ledger.head", {})          -> {head}
//	  .call("ledger.read", {from, backward, limit}) -> {entries}
//	  .call("instances", {definition})  -> [{id, key}]: an instanced root's
//	                                       open instances, in creation order

// recordedCall is one recorded call's result in a step's entries.
type recordedCall struct {
	Role   string          `json:"role"` // "call"
	Name   string          `json:"name"`
	Result json.RawMessage `json:"result"`
	// ActedFor is the subject of the participant the actor acts for
	// (docs/2026-11-10-design-connections.md §1); absent for the app.
	ActedFor string `json:"acted_for,omitempty"`
}

const roleCall = "call"

// actorTurn is one activation of an actor, an agent's included (an agent's
// receive is the loop, sdk/src/runtime.ts). Lifecycle is the kernel's: the
// first turn commits running, a terminate on a running actor commits
// closing and then, in the turn's next step, runs receive over the batch
// (the terminate in it) and commits closed. There are no phases: what an
// agent's receive does with a boot or a terminate is its own, read off the
// batch.
type actorTurn struct {
	act    *activation
	status domain.AgentStatus
	batch  []domain.Message
	// resumed is how many messages at the head of batch the unfinished turn
	// this one resumes had already consumed.
	resumed int
}

// newActorTurn binds an actor's turn. A turn that resumes an unfinished one
// (the node crashed after a recorded call), the claim's own (Activation.
// Unfinished; the actor's ledger outside the runtime), gets the batch the
// unfinished turn had, read back from the ledger (those messages were
// consumed by the steps it committed) and marked resumed, ahead of what is due now, and the
// recorded results for ctx.call to return without running again. An agent's
// receive tells the resumed messages apart: its loop continues from its
// journal, where they already are.
func newActorTurn(ctx context.Context, act *activation) (domain.Turn, error) {
	t := &actorTurn{act: act, status: act.tc.Agent.Status}
	unfinished, err := act.tc.Unfinished(ctx, act.tc.Ledger)
	if err != nil {
		return nil, fmt.Errorf("script: resume %s: %w", act.tc.Agent.ID, err)
	}
	if len(unfinished) > 0 {
		calls, consumed := resumeOf(unfinished)
		act.recorded = calls
		act.hostRecords = hostRecordsOf(unfinished)
		act.resumes = true
		if len(consumed) > 0 {
			before, err := consumedMessages(ctx, act.tc, consumed)
			if err != nil {
				return nil, fmt.Errorf("script: resume %s: %w", act.tc.Agent.ID, err)
			}
			t.batch = append(t.batch, before...)
			t.resumed = len(before)
			for _, m := range before {
				act.received = append(act.received, m.ID)
			}
		}
	}
	t.batch = append(t.batch, act.tc.Batch...)
	return t, nil
}

// resumeOf is what an unfinished turn's committed steps recorded: the calls'
// results in order, and the inbox seqs they consumed.
func resumeOf(steps []domain.TurnStep) ([]recordedCall, []int64) {
	var calls []recordedCall
	var seqs []int64
	for _, s := range steps {
		seqs = append(seqs, s.Processed...)
		var entries []json.RawMessage
		if json.Unmarshal(s.Entries, &entries) != nil {
			continue
		}
		for _, raw := range entries {
			var c recordedCall
			if json.Unmarshal(raw, &c) == nil && c.Role == roleCall && c.Name != "" {
				calls = append(calls, c)
			}
		}
	}
	return calls, seqs
}

// consumedMessages reads the messages of seqs back from the actor's own
// ledger (its received entries), oldest first. Without a ledger (a caller
// that is not the runtime) there is nothing to read.
func consumedMessages(ctx context.Context, tc domain.Activation, seqs []int64) ([]domain.Message, error) {
	if tc.Ledger == nil {
		return nil, nil
	}
	want := map[int64]bool{}
	for _, s := range seqs {
		want[s] = true
	}
	var out []domain.Message
	it := tc.Ledger.Back(ctx, 0)
	for len(want) > 0 {
		e, ok, err := it.Next(ctx)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if e.Kind != domain.ActorReceived || !want[e.Seq] {
			continue
		}
		delete(want, e.Seq)
		out = append(out, domain.Message{Seq: e.Seq, SessionID: tc.Session.ID, ToAgent: tc.Agent.ID, FromAgent: e.From,
			Kind: domain.MessageKind(e.Type), Payload: e.Body, DeliverAt: e.At, CreatedAt: e.At})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out, nil
}

func (t *actorTurn) Step(ctx context.Context, merged []domain.Message) (domain.Step, error) {
	if t.act.isClosed() {
		return domain.Step{}, ErrActivationClosed
	}
	t.act.step = t.act.tc.StepNumber()
	out, err := t.step(ctx, merged)
	if err == nil && out.State != nil {
		t.act.tc.Agent.State = out.State
	}
	if err != nil || out.Done {
		t.act.close()
	}
	return out, err
}

func (t *actorTurn) step(ctx context.Context, merged []domain.Message) (domain.Step, error) {
	t.batch = append(t.batch, merged...)
	a := t.act
	a.ctx = ctx
	a.fx.reset()
	// An operator's write of the inbox control is the host's, applied as
	// the step begins (inbox.go): the receive never sees it, and a batch
	// that held nothing else runs none.
	var writes int
	t.batch, t.resumed, writes = a.takeInboxWrites(t.batch, t.resumed)
	onlyWrites := writes > 0 && len(t.batch) == 0
	switch {
	case (t.status == domain.AgentRunning || t.status == domain.AgentParked) && hasKind(t.batch, domain.KindTerminate):
		// Forward one transition at a time: closing now; receive runs in the
		// next step, over the whole batch, terminate included.
		t.status = domain.AgentClosing
		return a.fx.output(domain.AgentClosing, false), nil
	case t.status == domain.AgentClosing:
		if err := a.receive(ctx, t.batch, t.resumed); err != nil {
			return domain.Step{}, err
		}
		if !a.actor {
			// An agent's close takes its held calls with it: a closed agent
			// asks nobody anything, and its read shows nothing waiting.
			if _, held := domain.HeldOf(a.currentState()); held {
				a.fx.state = domain.WithHeld(a.currentState(), nil)
			}
		}
		t.status = domain.AgentClosed
		return a.fx.output(domain.AgentClosed, true), nil
	case t.status == domain.AgentInitializing:
		if err := a.receive(ctx, t.batch, t.resumed); err != nil {
			return domain.Step{}, err
		}
		t.status = domain.AgentRunning
		return a.fx.output(domain.AgentRunning, true), nil
	case t.status == domain.AgentRunning && onlyWrites:
		return a.fx.output("", true), nil
	case t.status == domain.AgentRunning:
		if err := a.receive(ctx, t.batch, t.resumed); err != nil {
			return domain.Step{}, err
		}
		status := domain.AgentStatus("")
		if a.fx.closing {
			status = domain.AgentClosing
		}
		return a.fx.output(status, true), nil
	}
	return domain.Step{}, fmt.Errorf("script: actor %s is %s; nothing to run", a.tc.Agent.ID, t.status)
}

// actorMessageJSON is a message as a receive gets it, an actor's and an
// agent's alike: the wire message (vm.go), the entry itself as the binding
// brought it (docs/2026-10-04-design-agent.md 3d: no presentation by the kernel), and,
// for a binding's delivery, which binding brought it. The SDK's agent()
// presents a delivery to its hooks and its loop as it did before bindings
// (sdk/src/present.ts). Resumed marks a message the unfinished turn this
// one resumes had already consumed.
type actorMessageJSON struct {
	messageJSON
	Via     *actorViaJSON `json:"via,omitempty"`
	Resumed bool          `json:"resumed,omitempty"`
	// FromDefinition is the sending actor's definition name, given to a
	// relay (senderDefinitions): who said it, as its re-emission says.
	FromDefinition string `json:"fromDefinition,omitempty"`
}

// senderDefinitions gives a relay's batch (docs/model.md §3 "The relay")
// each sending actor's definition, read from the session's rows once per
// receive: what the relay's re-emission names as who said it. Any other
// definition's batch, and a host that cannot read the rows, is left as it
// is.
func (a *activation) senderDefinitions(ctx context.Context, wire []actorMessageJSON) error {
	r := a.app.loader.opts.Agents
	if r == nil || !a.app.Manifest.Agents[a.fx.name].Relay {
		return nil
	}
	need := false
	for _, m := range wire {
		need = need || (m.From != "" && m.Via == nil)
	}
	if !need {
		return nil
	}
	rows, err := r.ListAgents(ctx, a.tc.Session.ID)
	if err != nil {
		return fmt.Errorf("receive: read who sent: %w", err)
	}
	defs := make(map[string]string, len(rows))
	for _, row := range rows {
		defs[row.ID] = row.Template()
	}
	for i := range wire {
		if wire[i].From != "" && wire[i].Via == nil {
			wire[i].FromDefinition = defs[wire[i].From]
		}
	}
	return nil
}

// actorViaJSON is a delivery's binding (domain.Delivery) as a receive sees
// it (sdk/src/actor.ts ActorMessage.via).
type actorViaJSON struct {
	Made      string `json:"made"`  // spawn | definition | behavior
	Entry     string `json:"entry"` // outbox | event
	Pos       int64  `json:"pos,omitempty"`
	Depth     int    `json:"depth,omitempty"`
	SourceURN string `json:"sourceUrn,omitempty"`
}

// actorMessages is the batch as a receive gets it. The first resumed were
// consumed by the unfinished turn this one resumes.
func actorMessages(batch []domain.Message, resumed int) []actorMessageJSON {
	out := make([]actorMessageJSON, len(batch))
	for i, m := range batch {
		out[i].messageJSON = messageInfos([]domain.Message{m})[0]
		if v := m.Via; v != nil {
			out[i].Via = &actorViaJSON{Made: string(v.Made), Entry: v.Entry, Pos: v.Pos, Depth: v.Depth, SourceURN: v.SourceURN}
		}
		out[i].Resumed = i < resumed
	}
	return out
}

// receive runs the definition's receive over batch, an actor's and an
// agent's alike: an actor's returns the state it leaves; an agent's stages
// its state through its effects (setState, the loop's) and says when the
// model failed with no hook to answer for it.
func (a *activation) receive(ctx context.Context, batch []domain.Message, resumed int) error {
	a.batch = batch
	wire := actorMessages(batch, resumed)
	if err := a.senderDefinitions(ctx, wire); err != nil {
		return err
	}
	msgs, err := json.Marshal(wire)
	if err != nil {
		return err
	}
	out, err := a.callAsync(ctx, "receive", a.vm.ToValue(string(msgs)))
	if err != nil {
		return fmt.Errorf("receive: %w", err)
	}
	var res struct {
		State json.RawMessage `json:"state"`
		// Projection is what an actor's receive returned: what it shows of
		// itself (docs/core-model.md "What a step commits"); absent = it
		// returned nothing, and the previous one stands.
		Projection json.RawMessage `json:"projection"`
		Failed     bool            `json:"failed"` // an agent's: the loop failed and no onModelFailure hook answered
	}
	if err := json.Unmarshal([]byte(out.String()), &res); err != nil {
		return fmt.Errorf("receive: bad result %q: %w", out.String(), err)
	}
	if res.Failed {
		if a.fx.loopErr != nil {
			return a.fx.loopErr
		}
		return errors.New("receive: the loop failed")
	}
	if a.actor && len(res.Projection) > 0 && string(res.Projection) != "null" {
		a.fx.projection = res.Projection
	}
	if len(res.State) == 0 && !a.actor {
		return nil
	}
	if len(res.State) == 0 || res.State[0] != '{' {
		return fmt.Errorf("receive: the state must be a JSON object, not %s", res.State)
	}
	a.fx.state = res.State
	if a.actor {
		// the platform's key of an actor's state (its inbox control) is
		// the host's: its receive never saw it, and it is carried over
		a.fx.state = domain.WithAgentState(res.State, domain.AgentStateOf(a.tc.Agent.State))
	}
	return nil
}

// replay answers ctx.call on a resumed turn: the next recorded result when
// the handler makes the call it made before, {found: false} once every
// recorded call has been returned (the handler goes on past where the
// crash was). A handler that makes a different call than it recorded is
// not deterministic over its batch and state: the step fails.
func (e *effects) replay(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Name  string       `json:"name"`
		Meter domain.Meter `json:"meter"`
		// Label is the call's name and occurrence ("<name>#<n>"): its key
		// is built from it (turnCallKey) and handed to fn
		Label string `json:"label"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || in.Name == "" {
		return nil, errors.New("replay: the call's name is required")
	}
	if e.a.scope != nil {
		return nil, errors.New("call: a recorded call is an actor's; a tool call is already recorded")
	}
	if err := domain.CheckStepMeter(in.Meter); err != nil {
		// a counter of the kernel's own (steps) is the kernel's to add: the
		// call is refused before it runs, as its commit would refuse it
		return nil, err
	}
	if len(e.a.recorded) == 0 {
		// a call about to run: the counters it declares are asked first
		// (docs/2026-10-04-design-kernel.md §7, refuse)
		if err := e.a.meter().Allows(in.Meter.Counters()...); err != nil {
			return nil, err
		}
		e.beginCall(in.Name, in.Label)
		return json.Marshal(map[string]any{"found": false, "key": e.a.turnCallKey(in.Label)})
	}
	next := e.a.recorded[0]
	if next.Name != in.Name {
		return nil, fmt.Errorf("call(%q): the unfinished turn recorded %q here; a receive must make the same calls over the same batch and state", in.Name, next.Name)
	}
	e.a.recorded = e.a.recorded[1:]
	return json.Marshal(map[string]any{"found": true, "result": orNull(next.Result)})
}

// record commits a recorded call's result as a step of its own (a
// checkpoint that always commits), so a crash after it resumes with the
// result instead of running the call again. Without the runtime's
// checkpoints the entry rides with the step.
func (a *activation) record(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Name   string          `json:"name"`
		Meter  domain.Meter    `json:"meter"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(args, &in); err != nil || in.Name == "" {
		return nil, errors.New("record: the call's name is required")
	}
	entry, err := json.Marshal(recordedCall{Role: roleCall, Name: in.Name, Result: orNull(in.Result), ActedFor: a.actedFor()})
	if err != nil {
		return nil, fmt.Errorf("record: %w", err)
	}
	// what a module method its fn called reported (CallInfo.Cost) rides
	// with the result: committed once, never again by a resumed turn that
	// reads the result back
	spent, notes := a.fx.endCall(in.Name)
	meter := in.Meter.Plus(spent)
	if a.tc.Checkpoint == nil {
		a.withFX(func() { a.fx.entries = append(a.fx.entries, entry); a.fx.notes = append(a.fx.notes, notes...) })
		a.fx.addMeter(meter)
		return json.RawMessage(`{}`), nil
	}
	recorded, _ := json.Marshal([]json.RawMessage{entry})
	if err := a.gatedCheckpoint(ctx, ctx, a.tc.Checkpoint, domain.Step{Recorded: recorded, Meter: meter, Notes: notes}, domain.CheckpointOpts{Call: true}); err != nil {
		return nil, fmt.Errorf("record %s: %w", in.Name, err)
	}
	return json.RawMessage(`{}`), nil
}

// ledgerEntryJSON is one entry of the actor's own ledger as ctx.ledger
// yields it (sdk/src/actor.ts LedgerEntry).
type ledgerEntryJSON struct {
	Index int64           `json:"index"`
	Kind  string          `json:"kind"`
	Type  string          `json:"type"`
	Body  json.RawMessage `json:"body"`
	From  string          `json:"from"`
	To    string          `json:"to"`
	At    string          `json:"at"`
	Epoch int64           `json:"epoch"`
	Step  int             `json:"step"`
}

// maxLedgerRead bounds one ledger.read.
const maxLedgerRead = domain.LedgerPage

// ledgerOp answers ctx.ledger: the head, or up to limit entries from an
// index, forward or backward, through the activation's LedgerReader.
func (a *activation) ledgerOp(ctx context.Context, op string, args json.RawMessage) (json.RawMessage, error) {
	r := a.tc.Ledger
	if op == "ledger.head" {
		if r == nil {
			return json.RawMessage(`{"head":0}`), nil
		}
		h, err := r.Head(ctx)
		if err != nil {
			return nil, fmt.Errorf("ledger.head: %w", err)
		}
		return json.Marshal(map[string]int64{"head": h})
	}
	var in struct {
		From     int64 `json:"from"`
		Backward bool  `json:"backward"`
		Limit    int   `json:"limit"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, fmt.Errorf("ledger.read: %w", err)
	}
	if in.Limit <= 0 || in.Limit > maxLedgerRead {
		in.Limit = maxLedgerRead
	}
	out := []ledgerEntryJSON{}
	if r != nil {
		it := r.From(ctx, in.From)
		if in.Backward {
			it = r.Back(ctx, in.From)
		}
		for len(out) < in.Limit {
			e, ok, err := it.Next(ctx)
			if err != nil {
				return nil, fmt.Errorf("ledger.read: %w", err)
			}
			if !ok {
				break
			}
			out = append(out, ledgerEntryJSON{Index: e.Index, Kind: string(e.Kind), Type: e.Type, Body: orNull(e.Body),
				From: e.From, To: e.To, At: timeString(e.At), Epoch: e.Epoch, Step: e.Step})
		}
	}
	return json.Marshal(map[string]any{"entries": out})
}

// mayAddress refuses, at the call site, a send (or a subscription, a grant)
// to an address the actor does not hold: its own, its parent's, a child's
// (this step's spawns included), or one granted to it (domain.Holds). The
// commit refuses it anyway; here the handler hears why where it sent.
// Without Options.Agents only the structural addresses are known, and the
// commit decides the rest.
func (e *effects) mayAddress(to string) error {
	self := e.a.tc.Agent
	if to == "" {
		return errors.New("an address is required")
	}
	if to == self.ID || (to == self.ParentID && to != "") {
		return nil
	}
	for _, sp := range domain.SentSpawns(e.allSends()) {
		if string(sp.To) == to {
			return nil
		}
	}
	r := e.a.app.loader.opts.Agents
	if r == nil {
		return nil
	}
	rows, err := r.ListAgents(e.a.ctx, e.a.tc.Session.ID)
	if err != nil {
		return fmt.Errorf("check the address %s: %w", to, err)
	}
	for _, row := range rows {
		if row.ID == to && domain.Holds(self, row) {
			return nil
		}
	}
	return domain.NotAddressable(self.ID, domain.Address(to))
}

// rootByName is the addresses a send's to names (model.md §2.1 "Peer
// edges", domain.ResolveRootName): a singleton root's name is its row;
// "<definition>[<key>]" an instance's open row (none is
// conflict.not_addressable: a send never makes an instance);
// "<definition>[*]" every open instance's, in creation order, none an
// empty list. Anything else is taken as given, one address. Whether the
// sender holds each row is mayAddress's question (and the commit's).
func (e *effects) rootByName(to string) ([]string, error) {
	m := e.a.app.Manifest
	if def, _, ok := domain.ParseRootName(to); !ok || !slices.Contains(m.Roots, def) {
		return []string{to}, nil
	}
	r := e.a.app.loader.opts.Agents
	if r == nil {
		return nil, fmt.Errorf("the root %s is named, and this host cannot read the session's rows to find it", to)
	}
	rows, err := r.ListAgents(e.a.ctx, e.a.tc.Session.ID)
	if err != nil {
		return nil, fmt.Errorf("find the root %s: %w", to, err)
	}
	ids, named, err := domain.ResolveRootName(m, e.a.tc.Agent, rows, to)
	if err != nil {
		return nil, err
	}
	if !named {
		return []string{to}, nil
	}
	return ids, nil
}

// instancesOp is ctx.instances(definition): the open instances of an
// instanced root of the manifest, {id, key} in creation order, read from
// the session's rows as rootByName reads them (a read, as ledger.read is:
// what a behavior does with it is what its step commits). The actor must
// hold the definition (a peer edge to it, or @session): the list is the
// addresses it may send to.
func (a *activation) instancesOp(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Definition string `json:"definition"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, fmt.Errorf("instances: %w", err)
	}
	if !a.app.Manifest.IsInstanced(in.Definition) {
		return nil, fmt.Errorf("instances: %q is not an instanced root of this bundle", in.Definition)
	}
	self := a.tc.Agent
	if !slices.Contains(self.Granted, domain.RootAddress(in.Definition)) && !slices.Contains(self.Granted, domain.AddressSession) {
		return nil, fmt.Errorf("instances: %w", domain.NotAddressable(self.ID, domain.RootAddress(in.Definition)))
	}
	r := a.app.loader.opts.Agents
	if r == nil {
		return nil, fmt.Errorf("instances: this host cannot read the session's rows")
	}
	rows, err := r.ListAgents(ctx, a.tc.Session.ID)
	if err != nil {
		return nil, fmt.Errorf("instances: %w", err)
	}
	type instanceJSON struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	out := []instanceJSON{}
	for _, row := range domain.OpenInstances(rows, in.Definition) {
		out = append(out, instanceJSON{ID: row.ID, Key: row.InstanceKey})
	}
	return json.Marshal(out)
}

// sendAt is when a send is due: at (an instant), now plus in (a delay), or
// now.
func (e *effects) sendAt(at string, in *domain.Duration) (time.Time, error) {
	now := e.now()
	switch {
	case at != "" && in != nil:
		return time.Time{}, errors.New("give at or in, not both")
	case at != "":
		t, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return time.Time{}, fmt.Errorf("at %q is not an RFC 3339 instant", at)
		}
		return domain.Micro(t.UTC()), nil
	case in != nil:
		if in.D() < 0 {
			return time.Time{}, errors.New("a delay must not be negative")
		}
		return domain.Micro(now.Add(in.D())), nil
	}
	return now, nil
}

// subscribe stages a binding the step makes (ctx.subscribe,
// docs/2026-10-04-design-kernel.md §5): the source's outbox entries of the types
// named (all, when none is) to this actor's inbox, from now on. An actor
// source must be an address the actor holds, and not its own (unless with
// its descendants); a definition, forest or session source needs
// @session (domain.CheckSubscribe, which the commit applies anyway: here
// the handler hears why where it subscribed). A definition is one of the
// app's roots; a forest source leaves out the subscriber's own root.
func (e *effects) subscribe(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Source domain.BindingSource `json:"source"`
		Types  []string             `json:"types"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	self := e.a.tc.Agent
	src := in.Source
	switch src.Kind {
	case domain.BindActor:
		if src.Actor == self.ID && !src.Descendants {
			return nil, errors.New("subscribe: an actor does not subscribe to its own outbox")
		}
		if src.Actor != self.ID {
			if err := e.mayAddress(src.Actor); err != nil {
				return nil, fmt.Errorf("subscribe: %w", err)
			}
		}
	case domain.BindDefinition, domain.BindForest, domain.BindSession:
		if !slices.Contains(self.Granted, domain.AddressSession) {
			return nil, fmt.Errorf("subscribe: %w", domain.Conflict(domain.CodeNotAddressable,
				fmt.Sprintf("a %s source reaches past the addresses %s holds: only a holder of %s binds one", src.Kind, self.ID, domain.AddressSession)).WithRetryable(false))
		}
		switch src.Kind {
		case domain.BindDefinition:
			if m := e.a.app.Manifest; !slices.Contains(m.Roots, src.Definition) {
				return nil, fmt.Errorf("subscribe: %q is not a root definition of %s", src.Definition, m.App)
			}
			src.Actor = ""
		case domain.BindForest:
			src.Actor, src.Definition = rootOf(self), ""
		default:
			src = domain.BindingSource{Kind: domain.BindSession}
		}
	default:
		return nil, fmt.Errorf("subscribe: unknown source kind %q", src.Kind)
	}
	for _, t := range in.Types {
		if strings.TrimSpace(t) == "" {
			return nil, errors.New("subscribe: a type is a non-empty string")
		}
	}
	b := domain.Binding{
		ID: e.placedID(), Session: e.a.tc.Session.ID,
		Source: src, Types: slices.Clone(in.Types), Target: domain.BindingTarget{Actor: self.ID},
		Made: domain.MadeByBehavior, StartNow: true,
	}
	if err := b.Validate(); err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	e.subscriptions = append(e.subscriptions, b)
	return json.RawMessage(`{}`), nil
}

// rootOf is the root of a's tree: a itself, or the farthest of its
// ancestors.
func rootOf(a domain.Agent) string {
	if anc := domain.AncestorIDs(a); len(anc) > 0 && a.ParentID != "" {
		return anc[len(anc)-1]
	}
	return a.ID
}

// reportTypes is the spawn binding's types for what a parent wants from a
// child's outbox (ctx.spawn's wants): a child's reply rides on its outbox
// as a report (child_report), an agent child's and an actor child's alike,
// so wanting `reply` is wanting its reports; the kernel's notices about the
// child (child_event) always come. Other types are the child's own (an
// actor child's emits keep theirs).
func reportTypes(wants []string) []string {
	if len(wants) == 0 {
		return nil
	}
	out := []string{string(domain.KindChildEvent)}
	for _, w := range wants {
		if w == "reply" {
			w = string(domain.KindChildReport)
		}
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}
