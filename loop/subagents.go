package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The subagents module (model.md §6) contributes spawn and join to an agent
// whose row carries a `subagents` host module; send and broadcast (§7.3b)
// come with any relationship to talk over (a parent, children, or a peer
// group), see peerTools:
//
//   - spawn(template, task) builds a child from a listed template and stages
//     it; the child's row and boot message commit with the step that ran the
//     tool (§7.3 "spawn is immediate"), and its report arrives later as a
//     child_report carrying {"text", "exit_reason", "from"}.
//   - join(child_ids, timeout_seconds?, message?) records the join at
//     state.join and stages the deadline wake; the runtime's wake policy then
//     holds child reports back until every listed child has reported or the
//     wake is due. The join is pruned as reports are consumed and cleared
//     when it is met or times out. Every join call of a turn merges into one
//     join (one id, one wake, the latest deadline), and a join while one is
//     pending extends it (§7.3a). A message becomes a `status` outbox event.

const (
	defaultJoinTimeout = 120 * time.Second // when join is called without timeout_seconds
	maxJoinTimeout     = time.Hour         // so a model cannot park a parent for a day
)

// childTurn is what the turn knows of its children, under the builder's mu:
// the children whose report (or event) it consumed, in order, and whether a
// join's deadline wake fired (noteConsumed); and its spawns, by spawn key
// (the duplicate guard), how many count against the per-turn cap, every
// child id made (committed or staged; recovered ones too) and those
// children's rows as staged (their names are unique among this agent's
// children, §7.3a).
type childTurn struct {
	reported    map[string]bool
	reports     []string
	timedOut    bool
	spawnKeys   map[string]string
	spawnCount  int
	spawned     []string
	spawnedRows []domain.Agent
}

// spawnArgs are the spawn tool's arguments.
type spawnArgs struct {
	Template       string `json:"template"`
	Task           string `json:"task"`
	Name           string `json:"name"`
	Summary        string `json:"summary"`
	CheckupSeconds int    `json:"checkup_seconds"`
}

type bootPayload struct {
	Task    string `json:"task"`
	From    string `json:"from"`
	FromURN string `json:"from_urn"`
}

// subagentTools builds spawn and join for an agent with a subagents module;
// nil without one.
func (r *run) subagentTools() ([]domain.LoopTool, error) {
	cfg, ok, err := domain.SubagentsOf(r.agent)
	if err != nil {
		return nil, fmt.Errorf("subagents module: %w", err)
	}
	if !ok {
		return nil, nil
	}
	if r.e.cfg.Definitions == nil {
		return nil, fmt.Errorf("the engine has no Definitions; spawn needs them")
	}
	names := make([]string, 0, len(cfg.Templates))
	guidance := ""
	for _, tpl := range cfg.Templates {
		names = append(names, tpl.Template)
		if tpl.When != "" || tpl.Default {
			guidance = "\nTemplates:"
		}
	}
	if guidance != "" {
		for _, tpl := range cfg.Templates {
			guidance += "\n- " + tpl.Template
			if tpl.Default {
				guidance += " (default)"
			}
			if tpl.When != "" {
				guidance += ": " + tpl.When
			}
		}
	}
	def := cfg.DefaultTemplate()
	required := []string{"template", "task"}
	if def != "" {
		required = []string{"task"}
	}
	return []domain.LoopTool{
		{Name: "spawn",
			Description: "Starts a child agent from a template (one of: " + strings.Join(names, ", ") + ") to work on a task independently. " +
				"Returns the child's id and name at once; the child's answer arrives later as a report message. Call it once per task. " +
				"send, join and close accept the child's name in place of its id." + guidance,
			Parameters: schema(map[string]any{
				"template":        map[string]any{"type": "string", "enum": names},
				"task":            map[string]any{"type": "string"},
				"name":            map[string]any{"type": "string", "description": "optional: a short handle for the child, unique among your children (lowercase letters, digits, '-', '_'; e.g. 'dns-ttl'); default <template>-<n>"},
				"summary":         map[string]any{"type": "string", "description": "optional: one line (at most 120 characters) saying what the child is for; default the task's first line"},
				"checkup_seconds": map[string]any{"type": "integer", "description": "look in on the child this often while it runs (optional)"},
			}, required...),
			// mutative, not idempotent: a resume reports "outcome unknown"
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in spawnArgs
				_ = json.Unmarshal(args, &in)
				if strings.TrimSpace(in.Template) == "" {
					in.Template = def
				}
				return r.spawn(ctx, call, cfg, in, "")
			}},
		{Name: "join",
			Description: "Waits for the reports of the given children (ids or names): you will be woken once when every child has reported, " +
				"or when timeout_seconds (default 120) have passed. Call it once, listing every child id you are waiting for. " +
				"After calling join, stop and wait; do not answer the question yet.",
			Parameters: schema(map[string]any{
				"child_ids":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"timeout_seconds": map[string]any{"type": "integer"},
				"message": map[string]any{"type": "string", "description": "optional: a short note for the user when the wait may be noticeable " +
					"(e.g. 'Checking 8 forecasts, this may take a minute'); omit it when the wait is short"},
			}, "child_ids"),
			Annotations: domain.ToolAnnotations{Idempotent: true, EndsTurn: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					ChildIDs       []string `json:"child_ids"`
					TimeoutSeconds int      `json:"timeout_seconds"`
					Message        string   `json:"message"`
				}
				_ = json.Unmarshal(args, &in)
				return r.join(ctx, call, in.ChildIDs, in.TimeoutSeconds, in.Message)
			}},
		{Name: "close",
			Description: "Close children you no longer need once you have their reports (ids or names); keep one open to send it a follow-up.",
			Parameters:  schema(map[string]any{"child_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}, "child_ids"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					ChildIDs []string `json:"child_ids"`
				}
				_ = json.Unmarshal(args, &in)
				return r.close(ctx, call, in.ChildIDs)
			}},
	}, nil
}

// peerTools is send, for an agent with anyone to address (a parent, the
// module's children, a peer group, or a root a peer edge grants it), and
// broadcast, for one in a peer group or granting one (§7.3b). Nil for a
// root without children or peer roots.
func (r *run) peerTools(ctx context.Context) []domain.LoopTool {
	cfg, hasModule, _ := domain.SubagentsOf(r.agent)
	groups := map[string]bool{}
	for _, g := range r.agent.PeerGroups() {
		groups[g] = true
	}
	if hasModule {
		for _, t := range cfg.Templates {
			if t.Peers != "" {
				groups[t.Peers] = true
			}
		}
	}
	peerNames := r.peerRoots(ctx)
	if !hasModule && r.agent.ParentID == "" && len(groups) == 0 && len(peerNames) == 0 {
		return nil
	}
	desc := "Sends a message to one of your children (by the id or name spawn returned), to your parent, or to a peer in your group. " +
		"Use it for guidance to a child or a question to a sibling; the recipient sees it as a message from you at its next turn."
	toDesc := "the agent id, or your child's name"
	if len(peerNames) > 0 {
		desc += " You may also send to a peer root: " + strings.Join(peerNames, ", ") + " (by name)."
		for _, n := range peerNames {
			if strings.HasSuffix(n, "["+domain.AllInstances+"]") {
				desc += " <name>[<key>] is one open instance (by its key); <name>[*] is every open instance, one message each."
				break
			}
		}
		toDesc += ", or a peer root's name"
	}
	tools := []domain.LoopTool{
		{Name: "send",
			Description: desc,
			Parameters:  schema(map[string]any{"to": map[string]any{"type": "string", "description": toDesc}, "text": map[string]any{"type": "string"}}, "to", "text"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					To   string `json:"to"`
					Text string `json:"text"`
				}
				_ = json.Unmarshal(args, &in)
				return r.send(ctx, call, in.To, in.Text)
			}},
	}
	if len(groups) == 0 {
		return tools
	}
	names := make([]string, 0, len(groups))
	for g := range groups {
		names = append(names, g)
	}
	sort.Strings(names)
	return append(tools, domain.LoopTool{Name: "broadcast",
		Description: "Sends one message to every agent in a peer group (one of: " + strings.Join(names, ", ") + "): your own group, or a group you granted your children. " +
			"Each member sees it as a message from you at its next turn; the reply says how many were reached.",
		Parameters:  schema(map[string]any{"group": map[string]any{"type": "string", "enum": names}, "text": map[string]any{"type": "string"}}, "group", "text"),
		Annotations: domain.ToolAnnotations{Idempotent: true},
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Group string `json:"group"`
				Text  string `json:"text"`
			}
			_ = json.Unmarshal(args, &in)
			return r.broadcast(ctx, call, groups, in.Group, in.Text)
		}})
}

// peerRoots is how a root agent names the roots the bundle's peer edges
// let it reach (model.md §2.1: an edge is the recipient definition's
// address, domain.RootAddress, on every row of the sender's), in grant
// order: a singleton's name, an instanced root's "<definition>[<key>]" and
// "<definition>[*]" (domain.HeldRootNames). Nil for a child, an agent with
// no edge, or an engine without Agents.
func (r *run) peerRoots(ctx context.Context) []string {
	if r.agent.ParentID != "" || r.e.cfg.Agents == nil || !r.holdsRoots() {
		return nil
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		r.log.WarnContext(ctx, "list the session's agents for peer roots", slog.Any("error", err))
		return nil
	}
	return domain.HeldRootNames(r.agent, rows)
}

// holdsRoots says the agent holds a peer edge (a RootAddress grant).
func (r *run) holdsRoots() bool {
	for _, g := range r.agent.Granted {
		if _, ok := g.RootDefinition(); ok {
			return true
		}
	}
	return false
}

// peerRecipients is the rows a send's to names when it is a root a peer
// edge reaches (domain.ResolveHeldRootName, over the rows as they are now:
// an instance opened since the turn began is reached): named false when it
// is not such a name, and an error when it names no open row.
func (r *run) peerRecipients(ctx context.Context, to string) (ids []string, named bool, err error) {
	if r.agent.ParentID != "" || r.e.cfg.Agents == nil || !r.holdsRoots() {
		return nil, false, nil
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		return nil, false, fmt.Errorf("list the session's agents for %s: %w", to, err)
	}
	return domain.ResolveHeldRootName(r.agent, rows, to)
}

// broadcast stages one peer message per open member of the group this agent
// may address (§7.3b: "one insert per member"); membership is read at call
// time, so a sibling spawned later is reached by name.
func (r *run) broadcast(ctx context.Context, call domain.ToolCall, groups map[string]bool, group, text string) (json.RawMessage, error) {
	group, text = strings.TrimSpace(group), strings.TrimSpace(text)
	if group == "" || text == "" {
		return nil, fmt.Errorf("group and text are required")
	}
	if !groups[group] {
		return nil, fmt.Errorf("%q is not your group and not one you granted", group)
	}
	if r.e.cfg.Agents == nil {
		return nil, fmt.Errorf("the engine has no Agents; broadcast needs them")
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		return nil, fmt.Errorf("list the session's agents: %w", err)
	}
	now := r.e.cfg.Clock.Now()
	var msgs []domain.Message
	var reached []string
	for _, a := range rows {
		if a.ID == r.agent.ID || !a.InPeerGroup(group) || a.Status == domain.AgentClosed || a.Status == domain.AgentClosing || !domain.Holds(r.agent, a) {
			continue
		}
		msgs = append(msgs, domain.Message{
			ID: r.e.cfg.IDs.NewID(), SessionID: r.agent.SessionID, ToAgent: a.ID, FromAgent: r.agent.ID, Kind: domain.KindPeerMsg,
			Payload: mustJSON(map[string]string{"text": text, "group": group}), DeliverAt: now, CreatedAt: now,
		})
		reached = append(reached, a.ID)
	}
	r.b.stageWith(call, func(s *effects) { s.sends = append(s.sends, domain.MessageSends(msgs)...) })
	if reached == nil {
		reached = []string{}
	}
	return mustJSON(map[string]any{"sent": len(reached), "to": reached, "group": group}), nil
}

// spawn builds the child and stages it, with the first checkup when the
// template (or the call) asks for one.
//
// recovered is the id of a child whose spawn result a crashed epoch
// journaled without the child ever being created (recoverSpawns): the child
// is built again under that id, outside the fan-out guards.
func (r *run) spawn(ctx context.Context, call domain.ToolCall, cfg domain.SubagentsConfig, in spawnArgs, recovered string) (json.RawMessage, error) {
	template, task, checkupSeconds := in.Template, in.Task, in.CheckupSeconds
	if recovered == "" && !cfg.Allows(template) {
		return nil, fmt.Errorf("%q is not one of this agent's subagent templates", template)
	}
	// Budget levers first (§10.2): no spawns past the soft max's wrap-up
	// line or from an agent that has spent its cap; smaller ones in conserve.
	mode := r.budgetMode()
	// a refuse or stop threshold on cost_micros the agent has reached (its
	// allowance, an ancestor's, the session's under refuse)
	capped := r.b.meter.Allows(domain.CounterCostMicros) != nil
	if mode == domain.BudgetWrapUp || mode == domain.BudgetExhausted || capped {
		r.b.notice(domain.LedgerEventBudgetDenied, map[string]any{"event": "budget.denied", "lever": "spawn", "mode": mode, "cap_exhausted": capped, "template": template})
		return nil, fmt.Errorf("spawning is not available right now: this session is conserving its budget; finish with what you have")
	}
	if domain.DepthOf(r.agent.Path)+1 > domain.MaxTreeDepth {
		return nil, fmt.Errorf("the forest is as deep as it may go (%d levels); finish this task yourself", domain.MaxTreeDepth)
	}
	checkup := time.Duration(checkupSeconds) * time.Second
	var cap int64
	var closeOnReport bool
	for _, t := range cfg.Templates {
		if t.Template == template {
			if checkup <= 0 {
				checkup = t.Checkup.D()
			}
			cap = t.CapMicros
			closeOnReport = t.CloseOnReport
		}
	}
	if mode == domain.BudgetConserve {
		// lever 1 (§10.2): a conserve-mode child gets a share of the
		// headroom (BudgetConfig.ConserveChildFraction), or the template's
		// cap when that is smaller
		cfg := domain.BudgetOf(r.req.Turn.Session)
		head, ok := r.b.meter.Headroom(domain.CounterCostMicros)
		if !ok {
			head = max(cfg.Pool()-r.b.meter.Spent(domain.CapSession, domain.CounterCostMicros), 0)
		}
		cap = cfg.ConserveCap(cap, head)
	}
	task = strings.TrimSpace(task)
	if task == "" {
		return nil, fmt.Errorf("task is required: give the child one task to work on")
	}
	// Its name and summary (model.md §7.3a), checked before anything is
	// reserved; the name's uniqueness is settled with the reservation.
	requested := strings.TrimSpace(in.Name)
	if requested != "" {
		if err := domain.ValidateAgentName(requested); err != nil {
			return nil, err
		}
	}
	summary, err := domain.TaskSummary(in.Summary, task)
	if err != nil {
		return nil, err
	}
	// The fan-out guards (found by the soak: ~42 identical researchers in one
	// turn): the same template and task as a child spawned this turn, or one
	// of this agent's still running, answers with that child; past the
	// per-turn cap a spawn is refused. A recovered spawn (resume) is neither.
	key := spawnKey(template, task)
	if recovered == "" {
		if id, ok := r.existingChild(ctx, key); ok {
			r.b.audit(map[string]any{"event": "spawn.deduplicated", "template": template, "child": id})
			return r.existingResult(ctx, id, template), nil
		}
	}
	child, boot, now, err := r.newChild(cfg, spawnChild{template: template, task: task, summary: summary, requested: requested,
		recovered: recovered, cap: cap, closeOnReport: closeOnReport})
	if err != nil {
		return nil, err
	}
	urn := child.DefinitionURN
	listed := r.ownChildren(ctx)
	if id, existing, err := r.reserveSpawn(key, &child, requested, listed, recovered != "", cfg.SpawnsPerTurn()); err != nil {
		if !domain.HasCode(err, domain.CodeDuplicateName) {
			r.b.audit(map[string]any{"event": "spawn.capped", "template": template, "max": cfg.SpawnsPerTurn()})
		}
		return nil, err
	} else if existing {
		// a sibling call of the same response won the race for this task
		return r.existingResult(ctx, id, template), nil
	}
	sp := domain.SpawnSend(child, boot)
	sp.Grant = child.Granted
	r.b.stageWith(call, func(s *effects) {
		s.sends = append(s.sends, sp)
		if checkup > 0 {
			s.sends = append(s.sends, domain.MessageSend(r.checkupWake(child.ID, urn, checkup, now)))
		}
	})
	out := map[string]any{"child_id": child.ID, "name": child.Name, "template": template}
	if checkup > 0 {
		out["checkup_every"] = checkup.String()
	}
	return mustJSON(out), nil
}

// spawnChild is what a spawn asks of the child it builds.
type spawnChild struct {
	template, task, summary, requested, recovered string
	cap                                           int64
	closeOnReport                                 bool
}

// newChild builds a spawn's child row and its boot message from the
// template (the definition the parent's app names), with its summary,
// lifetime, peer grant, allowance and report settings; now is when it was
// made.
func (r *run) newChild(cfg domain.SubagentsConfig, in spawnChild) (child domain.Agent, boot domain.Message, now time.Time, err error) {
	template, task, summary, requested, recovered, cap, closeOnReport := in.template, in.task, in.summary, in.requested, in.recovered, in.cap, in.closeOnReport
	parent := r.agent
	app, _, version, err := domain.ParseDefinitionURN(parent.DefinitionURN)
	if err != nil {
		return domain.Agent{}, domain.Message{}, time.Time{}, err
	}
	urn := domain.DefinitionURN(app, template, version)
	def, err := r.e.cfg.Definitions.Definition(r.req.Turn.Session, urn)
	if err != nil {
		return domain.Agent{}, domain.Message{}, time.Time{}, fmt.Errorf("load template %q: %w", urn, err)
	}
	now = r.e.cfg.Clock.Now()
	childID := recovered
	if childID == "" {
		childID = domain.PlacedIDs(r.e.cfg.IDs, r.agent.SessionID).NewID() // the session's placement
	}
	state := initialState(def)
	if !def.IsActor() && summary != "" {
		// an agent child's summary is its own state (an actor's state is
		// the bundle's alone)
		state = domain.UpdateAgentState(state, func(s *domain.AgentState) { s.Summary = summary })
	}
	child = domain.Agent{
		ID: childID, SessionID: parent.SessionID, ParentID: parent.ID, DefinitionURN: urn,
		Modules: copyModules(def.Modules), Status: domain.AgentInitializing, State: state, CreatedAt: now,
		// who it acts for is its parent's (docs/2026-11-10-design-connections.md §1):
		// the model's spawn tool takes no for
		Principal: parent.Principal.Normal(),
	}
	if !def.IsActor() {
		// a read shows an agent child's summary from the spawn on: its
		// projection (an actor child's is its behavior's to return)
		child.Projection = domain.ProjectAgent(state)
	}
	if recovered != "" {
		child.Name = requested // the name its journaled result gave it ("" before names: generated)
	}
	// The settings' lifetime the session pinned for this template wins over
	// the bundle's module, as it does for roots at creation.
	if err := pinnedParams(r.req.Turn.Session).StampLifetime(template, child.Modules); err != nil {
		return domain.Agent{}, domain.Message{}, time.Time{}, err
	}
	life, err := domain.LifetimeOf(child)
	if err != nil {
		return domain.Agent{}, domain.Message{}, time.Time{}, err
	}
	child.MaxLifetimeAt = now.Add(life.Max.D())
	child.Idle = domain.ChildLifetime(life).Idle
	if group := cfg.PeersOf(template); group != "" {
		// the parent's grant of its peer group (§7.3b): the child holds the
		// group's address, and reaches every sibling that does
		child.Granted = []domain.Address{domain.PeersAddress(group)}
	}
	if cap > 0 {
		// its allowance (§10.1): a subtree cap on cost_micros; its spend
		// also counts against this agent's own and every ancestor's
		child.Caps = []domain.Cap{domain.AllowanceCap(cap)}
	}
	// then the caps the session pinned for its definition
	// (agents.<name>.caps), as a root of it takes them at creation
	child.Caps = append(child.Caps, pinnedParams(r.req.Turn.Session).CapsFor(template)...)
	if closeOnReport {
		child.Modules[domain.ModuleReport] = mustJSON(domain.ReportConfig{CloseOnReport: true})
	}
	if def.Relay {
		// a relay is a place people talk (docs/model.md §3 "The relay"): a
		// spawned one speaks to the clients on its parent's surface
		child.Modules[domain.ModuleHTTP] = domain.ExposedSurface(parent)
	}
	boot = domain.Message{
		ID: r.e.cfg.IDs.NewID(), SessionID: parent.SessionID, ToAgent: child.ID, FromAgent: parent.ID, Kind: domain.KindBoot,
		Payload: mustJSON(bootPayload{Task: task, From: parent.ID, FromURN: parent.DefinitionURN}), DeliverAt: now, CreatedAt: now,
	}
	return child, boot, now, nil
}

// send stages a peer message (§7.3b); the store refuses the commit if the
// recipient is not this agent's parent, child, or peer. The tool itself
// checks the same rule first (with Config.Agents, the coordination store):
// a recipient that is not this agent's parent, a child, or a peer is
// refused here instead of silently becoming a peer_msg row the store drops
// (the soak: a researcher believed it had reached "dana.k@example.org" and
// "billing_department", neither of which existed).
func (r *run) send(ctx context.Context, call domain.ToolCall, to, text string) (json.RawMessage, error) {
	to, text = strings.TrimSpace(to), strings.TrimSpace(text)
	if to == "" || text == "" {
		return nil, fmt.Errorf("to and text are required")
	}
	var listed []domain.Agent
	to = r.resolveChild(ctx, to, &listed) // a child's name stands for its id (§7.3a)
	// a peer root's name stands for its row, or an instanced root's
	// <name>[*] for each open instance's (model.md §2.1)
	ids, named, err := r.peerRecipients(ctx, to)
	if err != nil {
		return nil, err
	}
	if named {
		if _, key, _ := domain.ParseRootName(to); key == domain.AllInstances {
			return r.sendEach(ctx, call, ids, text)
		}
		to = ids[0]
	}
	if to == r.agent.ID {
		return nil, fmt.Errorf("that is your own id")
	}
	unverified, err := r.verifyRecipient(ctx, to)
	if err != nil {
		return nil, err
	}
	r.stagePeerMsg(call, to, text)
	out := map[string]any{"sent": true, "to": to}
	if unverified {
		out["unverified"] = true
	}
	return mustJSON(out), nil
}

// sendEach is send to every open instance a <name>[*] names: one message
// each, in creation order (a group is not an addressee, model.md §2.1),
// each checked as one send is; none open is no message and no error.
func (r *run) sendEach(ctx context.Context, call domain.ToolCall, ids []string, text string) (json.RawMessage, error) {
	reached := []string{}
	for _, id := range ids {
		if id == r.agent.ID {
			continue
		}
		if _, err := r.verifyRecipient(ctx, id); err != nil {
			return nil, err
		}
		reached = append(reached, id)
	}
	for _, id := range reached {
		r.stagePeerMsg(call, id, text)
	}
	return mustJSON(map[string]any{"sent": len(reached), "to": reached}), nil
}

// stagePeerMsg stages one peer message to to with the tool call.
func (r *run) stagePeerMsg(call domain.ToolCall, to, text string) {
	now := r.e.cfg.Clock.Now()
	m := domain.Message{
		ID: r.e.cfg.IDs.NewID(), SessionID: r.agent.SessionID, ToAgent: to, FromAgent: r.agent.ID, Kind: domain.KindPeerMsg,
		Payload: mustJSON(map[string]string{"text": text}), DeliverAt: now, CreatedAt: now,
	}
	r.b.stageWith(call, func(s *effects) {
		s.sends = append(s.sends, domain.MessageSend(m))
		// A new task for a child is owed a new report (model.md §7.3a): drop
		// any durable "reported" entry it has. Harmless when to is not a
		// child (applyChildrenChanges only clears an entry that exists).
		s.childrenCleared = append(s.childrenCleared, to)
	})
}

// verifyRecipient checks that to is an agent this one may address (its
// parent, a child, or a peer, model.md §7.3b) before send stages a
// message to it. Two checks need no store read at all, and always run: to
// is this agent's known parent, or a child this turn's own spawn calls
// already staged (a just-spawned child commits only with the turn's final
// result, so an Agents reader would not find it yet even in production).
// Past that, with an Agents reader, the full check runs (GetAgent, then
// domain.Holds; or ListAgents, for a peer or to name the real children and
// parent in the refusal). unverified is true only when the reader itself
// failed (a store problem, not evidence the recipient does not exist); the
// call then proceeds as it always did and the result says so. Without an
// Agents reader and neither local check satisfied, the recipient is
// refused: the soak's researcher believed it had reached
// "dana.k@example.org" and "billing_department", neither of which is its
// parent or anything it spawned.
func (r *run) verifyRecipient(ctx context.Context, to string) (unverified bool, err error) {
	if to != "" && to == r.agent.ParentID {
		return false, nil
	}
	if r.spawnedThisTurn(to) {
		return false, nil
	}
	refusal := func() error {
		var children []string
		if r.e.cfg.Agents != nil {
			if rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID); err == nil {
				for _, a := range rows {
					if a.ParentID == r.agent.ID {
						children = append(children, a.ID)
					}
				}
			}
		}
		childrenJSON, _ := json.Marshal(children)
		return fmt.Errorf("%q is not an agent you can message; children: %s, parent: %s", to, childrenJSON, r.agent.ParentID)
	}
	if r.e.cfg.Agents == nil {
		return false, refusal()
	}
	target, gerr := r.e.cfg.Agents.GetAgent(ctx, to)
	switch {
	case gerr == nil:
		if domain.Holds(r.agent, target) {
			return false, nil
		}
	case !domain.HasCode(gerr, "not_found"):
		return true, nil // a store problem, not evidence the recipient does not exist
	}
	return false, refusal()
}

// spawnedThisTurn reports whether id is a child this turn's own spawn
// calls made (r.kids.spawned: a call's spawn commits with its result's
// checkpoint, so r.b.staged no longer holds it); self-verifiable without a
// store read.
func (r *run) spawnedThisTurn(id string) bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	return contains(r.kids.spawned, id)
}

// spawnKey is what makes two spawns the same: the template and the task,
// case and spacing aside.
func spawnKey(template, task string) string {
	return template + "\x00" + strings.ToLower(strings.Join(strings.Fields(task), " "))
}

// existingChild is the child a spawn of key would repeat: one this turn
// spawned, or one of this agent's children spawned in an earlier turn (its
// spawn call and result are in the history) that is still running. The
// latter needs Agents to say so; without them only this turn's count.
func (r *run) existingChild(ctx context.Context, key string) (string, bool) {
	r.b.mu.Lock()
	id, ok := r.kids.spawnKeys[key]
	r.b.mu.Unlock()
	if ok {
		return id, true
	}
	if r.e.cfg.Agents == nil {
		return "", false
	}
	for _, id := range spawnsInHistory(r.conv.history)[key] {
		child, err := r.e.cfg.Agents.GetAgent(ctx, id)
		if err != nil || child.ParentID != r.agent.ID {
			continue
		}
		if child.Status != domain.AgentClosed && child.Status != domain.AgentClosing {
			return id, true
		}
	}
	return "", false
}

// reserveSpawn records a spawn of key as child for this turn, under the
// per-turn cap: a sibling call that reserved key first wins (existing), and
// a spawn past max is refused. It names the child (model.md §7.3a) under
// the same lock, so parallel spawns of one response never share a name:
// requested, unique among listed (this agent's children as the store has
// them) and this turn's own; or <template>-<n>. A recovered spawn is
// recorded and never refused, and keeps the name its result gave it.
func (r *run) reserveSpawn(key string, child *domain.Agent, requested string, listed []domain.Agent, recovered bool, limit int) (string, bool, error) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.kids.spawnKeys == nil {
		r.kids.spawnKeys = map[string]string{}
	}
	if !recovered {
		if prior, ok := r.kids.spawnKeys[key]; ok {
			return prior, true, nil
		}
		if r.kids.spawnCount >= limit {
			return "", false, fmt.Errorf("spawn limit for this turn reached (%d); join the children you have", limit)
		}
	}
	if child.Name == "" {
		siblings := listed
		for _, a := range r.kids.spawnedRows {
			if !hasAgent(listed, a.ID) {
				siblings = append(siblings, a)
			}
		}
		name, err := domain.ChildName(siblings, child.Template(), requested)
		if err != nil {
			return "", false, err
		}
		child.Name = name
	}
	if !recovered {
		r.kids.spawnCount++
	}
	r.kids.spawnKeys[key] = child.ID
	r.kids.spawned = append(r.kids.spawned, child.ID)
	r.kids.spawnedRows = append(r.kids.spawnedRows, *child)
	return child.ID, false, nil
}

// existingResult is a deduplicated spawn's result: the child it repeats,
// by id and (when it has one) name.
func (r *run) existingResult(ctx context.Context, id, template string) json.RawMessage {
	out := map[string]any{"child_id": id, "template": template, "existing": true}
	if name := r.childName(ctx, id); name != "" {
		out["name"] = name
	}
	return mustJSON(out)
}

// ownChildren is this agent's children as the store has them (closed ones
// included); nil without an Agents reader or when the read fails (logged:
// names then count this turn's spawns only).
func (r *run) ownChildren(ctx context.Context) []domain.Agent {
	if r.e.cfg.Agents == nil {
		return nil
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		r.log.WarnContext(ctx, "children: list agents", slog.Any("error", err))
		return nil
	}
	var out []domain.Agent
	for _, a := range rows {
		if a.ParentID == r.agent.ID {
			out = append(out, a)
		}
	}
	return out
}

// childName is the name of child id: from this turn's spawns, else its row;
// "" when neither knows it.
func (r *run) childName(ctx context.Context, id string) string {
	r.b.mu.Lock()
	for _, a := range r.kids.spawnedRows {
		if a.ID == id {
			r.b.mu.Unlock()
			return a.Name
		}
	}
	r.b.mu.Unlock()
	if r.e.cfg.Agents != nil {
		if a, err := r.e.cfg.Agents.GetAgent(ctx, id); err == nil {
			return a.Name
		}
	}
	return ""
}

// resolveChild maps ref to a child's id when it is the name of one of this
// agent's children (this turn's spawns first, then the store's rows, read
// at most once into *listed); any other ref (an id, a parent, a peer) is
// returned trimmed but as given. Names are unique among a parent's
// children, so a name names one child.
func (r *run) resolveChild(ctx context.Context, ref string, listed *[]domain.Agent) string {
	ref = strings.TrimSpace(ref)
	if domain.ValidateAgentName(ref) != nil {
		return ref // not a name at all (an id is longer than any name)
	}
	r.b.mu.Lock()
	for _, a := range r.kids.spawnedRows {
		if a.Name == ref {
			r.b.mu.Unlock()
			return a.ID
		}
	}
	r.b.mu.Unlock()
	if *listed == nil {
		*listed = r.ownChildren(ctx)
		if *listed == nil {
			*listed = []domain.Agent{} // read once, even when empty
		}
	}
	for _, a := range *listed {
		if a.Name == ref {
			return a.ID
		}
	}
	return ref
}

// children is this agent's children as a join reads them: this turn's
// spawns (staged, and recovered on resume) and the store's rows. sure is
// false when the store could not say (no Agents reader, or the read
// failed): a ref no known child answers to is then taken as an id, as it
// was before a join checked its children.
type children struct {
	rows []domain.Agent
	sure bool
}

// joinable is this agent's children as of now (children).
func (r *run) joinable(ctx context.Context) children {
	r.b.mu.Lock()
	rows := append([]domain.Agent(nil), r.kids.spawnedRows...)
	r.b.mu.Unlock()
	sure := false
	if r.e.cfg.Agents != nil {
		listed, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
		if err != nil {
			r.log.WarnContext(ctx, "join: list agents", slog.Any("error", err))
		} else {
			sure = true
			for _, a := range listed {
				if a.ParentID == r.agent.ID && !hasAgent(rows, a.ID) {
					rows = append(rows, a)
				}
			}
		}
	}
	return children{rows: rows, sure: sure}
}

// resolve is the id of the child ref names: by its id, else by its name
// (unique among a parent's children). ok is false when no child answers to
// ref and the store could say so.
func (c children) resolve(ref string) (string, bool) {
	for _, a := range c.rows {
		if a.ID == ref {
			return a.ID, true
		}
	}
	for _, a := range c.rows {
		if a.Name != "" && a.Name == ref {
			return a.ID, true
		}
	}
	return ref, !c.sure
}

// urn is the definition of child id ("" when none is known).
func (c children) urn(id string) string {
	for _, a := range c.rows {
		if a.ID == id {
			return a.DefinitionURN
		}
	}
	return ""
}

// reportsNever says the definition urn declares that its instances never
// report (domain.AgentDef.Reports: the SDK's workspace). False when it
// cannot be read: such a child is waited on, as any other.
func (r *run) reportsNever(urn string) bool {
	if urn == "" || r.e.cfg.Definitions == nil {
		return false
	}
	def, err := r.e.cfg.Definitions.Definition(r.req.Turn.Session, urn)
	return err == nil && !def.Reports()
}

// list names the children for an error the model reads: "name (id)", or
// the id of a child with no name; "none" for none.
func (c children) list() string {
	if len(c.rows) == 0 {
		return "none"
	}
	out := make([]string, len(c.rows))
	for i, a := range c.rows {
		out[i] = a.ID
		if a.Name != "" {
			out[i] = a.Name + " (" + a.ID + ")"
		}
	}
	return strings.Join(out, ", ")
}

func hasAgent(list []domain.Agent, id string) bool {
	for _, a := range list {
		if a.ID == id {
			return true
		}
	}
	return false
}

// spawnsInHistory maps spawn keys to the children the journaled spawn
// calls created, oldest first: each spawn call paired with its result.
func spawnsInHistory(items []domain.Item) map[string][]string {
	args := map[string]string{} // call id → key
	out := map[string][]string{}
	for _, it := range items {
		switch {
		case it.Kind() == domain.ItemFunctionCall && it.Name == "spawn":
			var in struct {
				Template string `json:"template"`
				Task     string `json:"task"`
			}
			if json.Unmarshal([]byte(it.Arguments), &in) == nil {
				args[it.CallID] = spawnKey(in.Template, strings.TrimSpace(in.Task))
			}
		case it.Kind() == domain.ItemFunctionCallResult:
			if key, ok := args[it.CallID]; ok {
				if id := spawnedChild(it.OutputText()); id != "" {
					out[key] = append(out[key], id)
				}
			}
		}
	}
	return out
}

// spawnedName is the child name a spawn result gives ("" for an error, or
// a result from before names).
func spawnedName(output string) string {
	var res struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(output), &res) != nil {
		return ""
	}
	return res.Name
}

// spawnedChild is the child id a spawn result names ("" for an error):
// child_id, or child in rows journaled before it was renamed.
func spawnedChild(output string) string {
	var res struct {
		ChildID string `json:"child_id"`
		Child   string `json:"child"`
	}
	if json.Unmarshal([]byte(output), &res) != nil {
		return ""
	}
	if res.ChildID != "" {
		return res.ChildID
	}
	return res.Child
}

// recoverSpawns repairs a crashed epoch journaled before spawns committed
// with their call's checkpoint (found by the soak, kill #4): a spawn result
// in the resumed rows whose child was never created (no agent row, no spawn
// event) is spawned again under the same id, from the call's arguments, so
// the model's join on it is not a wait on a ghost. Since a spawn's child
// commits with the row that journals its result, a resumed result whose
// child is missing can only come from such an epoch; the check is one read
// per journaled spawn result of the resumed epoch. The recovered spawn
// commits with the final step; a crash before it is recovered the same way.
func (r *run) recoverSpawns(ctx context.Context) {
	if len(r.conv.resumeSteps) == 0 {
		return
	}
	// The journaled call is the authority: it passed the template check
	// when it ran. The module, when the row carries one, still supplies the
	// template's settings (cap, checkup, peers).
	cfg, _, err := domain.SubagentsOf(r.agent)
	if err != nil || r.e.cfg.Definitions == nil {
		return
	}
	items := journalItems(r.conv.resumeSteps)
	calls := map[string]domain.Item{}
	var known map[string]bool // children the ledger recorded; read once
	for _, it := range items {
		if it.Kind() == domain.ItemFunctionCall && it.Name == "spawn" {
			calls[it.CallID] = it
			continue
		}
		c, isSpawn := calls[it.CallID]
		if it.Kind() != domain.ItemFunctionCallResult || !isSpawn {
			continue
		}
		id := spawnedChild(it.OutputText())
		if id == "" {
			continue
		}
		exists, sure := r.childExists(ctx, id, &known)
		if !sure || exists {
			continue
		}
		var in spawnArgs
		_ = json.Unmarshal([]byte(c.Arguments), &in)
		in.Name = spawnedName(it.OutputText()) // the name its result gave it; "" for a result from before names
		// a nil call carries no bucket: the spawn is the run's, for the final step
		if _, err := r.spawn(ctx, nil, cfg, in, id); err != nil {
			r.log.WarnContext(ctx, "resume: a journaled spawn's child was never created and cannot be now", slog.String("child", id), slog.Any("error", err))
			r.b.audit(map[string]any{"event": "spawn.lost", "child": id, "call_id": c.CallID, "error": err.Error()})
			r.conv.pending = append(r.conv.pending, domain.UserText(fmt.Sprintf("[runtime] child %s was never started: the runtime restarted before it was created, and it could not be started now (%v). Do not wait for it.", id, err)))
			continue
		}
		r.log.WarnContext(ctx, "resume: a journaled spawn's child was never created; spawned again", slog.String("child", id), slog.String("template", in.Template))
		r.b.audit(map[string]any{"event": "spawn.recovered", "child": id, "call_id": c.CallID, "template": in.Template})
	}
}

// childExists says whether a child row exists: through Agents, else
// through the session's spawn events (read once into known). sure is false
// when neither can tell.
func (r *run) childExists(ctx context.Context, id string, known *map[string]bool) (exists, sure bool) {
	if r.e.cfg.Agents != nil {
		_, err := r.e.cfg.Agents.GetAgent(ctx, id)
		switch {
		case err == nil:
			return true, true
		case domain.HasCode(err, "not_found"):
			return false, true
		}
		r.log.WarnContext(ctx, "resume: cannot read a spawned child", slog.String("child", id), slog.Any("error", err))
		return false, false
	}
	if r.e.cfg.Ledger == nil {
		return false, false
	}
	if *known == nil {
		events, err := domain.SessionEvents(ctx, r.e.cfg.Ledger, r.agent.SessionID, func(k string) bool { return k == domain.LedgerEventSpawn })
		if err != nil {
			r.log.WarnContext(ctx, "resume: cannot read the spawn events", slog.Any("error", err))
			return false, false
		}
		*known = map[string]bool{}
		for _, e := range events {
			if c := spawnedChild(string(e.Payload)); c != "" {
				(*known)[c] = true
			}
		}
	}
	return (*known)[id], true
}

// checkupWake is the parent's self-wake to look in on a child (§7.3a).
func (r *run) checkupWake(childID, urn string, every time.Duration, now time.Time) domain.Message {
	self := r.agent
	return domain.Message{
		ID: r.e.cfg.IDs.NewID(), SessionID: self.SessionID, ToAgent: self.ID, FromAgent: self.ID, Kind: domain.KindWake,
		Payload:   mustJSON(domain.CheckupPayload{Kind: domain.WakeCheckup, Child: childID, Template: urn, EverySeconds: int(every / time.Second)}),
		DeliverAt: now.Add(every), CreatedAt: now,
	}
}

// checkup renders a due checkup for the model and re-stages the next one
// while the child runs; a checkup on a child that has reported or closed
// is stale and says nothing.
func (r *run) checkup(ctx context.Context, call domain.ToolCall, m domain.Message, cp domain.CheckupPayload) (domain.Item, bool) {
	if _, ok := r.childReportEpoch(cp.Child); ok {
		return domain.Item{}, false
	}
	now := r.e.cfg.Clock.Now()
	text := fmt.Sprintf("checking on child %s (%s)", cp.Child, cp.Template)
	if r.e.cfg.Agents != nil {
		child, err := r.e.cfg.Agents.GetAgent(ctx, cp.Child)
		if err != nil {
			r.log.WarnContext(ctx, "checkup: child not found", slog.String("child", cp.Child), slog.Any("error", err))
			return domain.Item{}, false
		}
		if child.Status == domain.AgentClosed || child.Status == domain.AgentClosing {
			return domain.Item{}, false // its report or event says more than a checkup would
		}
		last := "never"
		if child.LastTurnAt != nil {
			last = now.Sub(*child.LastTurnAt).Truncate(time.Second).String() + " ago"
		}
		inFlight := ""
		if child.LeaseHolder != "" {
			inFlight = ", a turn is in flight"
		}
		phase := ""
		if p := domain.Shown(child).Phase; p != "" {
			phase = ", phase " + p
		}
		text = fmt.Sprintf("checkup on child %s (%s): %s%s, %d turns, last turn %s, spent $%.4f%s. Send it guidance, wait, or terminate it.",
			cp.Child, child.DefinitionURN, child.Status, phase, child.TurnCount, last, float64(domain.Spent(child))/1e6, inFlight)
	}
	every := time.Duration(cp.EverySeconds) * time.Second
	if every > 0 {
		r.b.stageWith(call, func(s *effects) {
			s.sends = append(s.sends, domain.MessageSend(r.checkupWake(cp.Child, cp.Template, every, now)))
		})
	}
	it := domain.UserText(text)
	it.Arbor = &domain.ItemMeta{Kind: string(m.Kind), From: m.FromAgent, Seq: m.Seq}
	return it, true
}

// join stages a join over the children that have not reported in this turn;
// the turn's join calls merge (effects.addJoin) and a pending join is extended
// (effectiveJoin). A join ends the turn, so the step that answers it is the
// final one, and the join's id and deadline wake are made for that step's
// commit (joinState, from finish). The result says what the agent now waits
// for in total; execute rewrites it once every call of the response has
// merged. A join over children that have all reported already (in this turn,
// when the reports arrived while it ran, or an earlier one) stages nothing
// and does not end the turn (effects.continues): no report would wake the
// agent again, so the model reads the result and goes on.
//
// Each child is resolved once, here, to its id: by its id or the name the
// agent gave it at the spawn (this turn's spawns, which a response's join
// runs after, or the store's rows). The join, its deadline wake and what
// the wake policy reads keep ids, since reports arrive by id; the result
// names each child as the model did. A ref that is no child's is the
// tool's error naming the children the agent has (found by the team
// story: a join by names waited on the names until its timeout).
func (r *run) join(ctx context.Context, call domain.ToolCall, refs []string, timeoutSeconds int, message string) (json.RawMessage, error) {
	seen := map[string]bool{}
	kids := r.joinable(ctx)
	named := map[string]string{} // id → as the model named it
	var waiting, skipped, unknown, silent []string
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		// a child is resolved once, here, to its id (§7.3a): the name the
		// agent gave it at the spawn, or the id itself
		id, ok := kids.resolve(ref)
		if !ok {
			unknown = append(unknown, ref)
			continue
		}
		if seen[id] {
			continue
		}
		seen[id], named[id] = true, ref
		if r.reportsNever(kids.urn(id)) {
			// a workspace answers calls and never reports (domain.AgentDef.
			// Reports): nothing to wait for, and the model is told what to do
			silent = append(silent, ref+" is a workspace: it does not report; use its tools")
			continue
		}
		// childReportEpoch consults the durable set and this activation's
		// own history too, not just this turn's own batch (r.kids.reported): a
		// child that reported in an earlier activation is skipped at once
		// instead of waiting out the deadline (the soak: turns of 64s-120s).
		if _, ok := r.childReportEpoch(id); ok {
			skipped = append(skipped, ref)
			continue
		}
		waiting = append(waiting, id)
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("not your children: %s; your children: %s", strings.Join(unknown, ", "), kids.list())
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("child_ids is required: list the ids returned by spawn")
	}
	if len(waiting) == 0 {
		r.b.stageWith(call, func(s *effects) { s.continues = true })
		note := "every listed child already reported; nothing to wait for"
		switch {
		case len(silent) > 0 && len(skipped) == 0:
			note = strings.Join(silent, "; ") + ". Nothing to wait for"
		case len(silent) > 0:
			note = strings.Join(silent, "; ") + "; every other listed child already reported. Nothing to wait for"
		}
		return mustJSON(map[string]any{"note": note}), nil
	}
	timeout := time.Duration(timeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultJoinTimeout
	}
	if timeout > maxJoinTimeout {
		timeout = maxJoinTimeout
	}
	j := &joinStage{children: waiting, named: named, deadline: r.e.cfg.Clock.Now().Add(timeout), timeout: timeout, message: strings.TrimSpace(message)}
	var notes []string
	if len(skipped) > 0 {
		notes = append(notes, "already reported: "+strings.Join(skipped, ", "))
	}
	j.note = strings.Join(append(notes, silent...), "; ")
	r.b.stageWith(call, func(s *effects) { s.addJoin(j) })
	return r.joinResult(j), nil
}

// close terminates the given children and their subtrees, through the
// same path a hook's terminate(childId) uses (a terminate sent to each
// child, model.md §7.6), committed with the call's result: a parent closes children it no longer needs once it has their
// reports, so they stop lingering `running` and cluttering the children
// block. An id that is not this agent's child refuses the whole call (the
// model should not guess); one already closed is skipped, not an error
// (idempotent). Without an Agents reader, only a child this turn's own
// spawn calls made can be verified (self-verifiable, like send's).
func (r *run) close(ctx context.Context, call domain.ToolCall, ids []string) (json.RawMessage, error) {
	seen := map[string]bool{}
	var listed []domain.Agent // the store's children, read once for names
	var toClose, already, refused []string
	for _, id := range ids {
		id = r.resolveChild(ctx, id, &listed) // a name stands for its id (§7.3a)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if r.e.cfg.Agents == nil {
			if r.spawnedThisTurn(id) {
				toClose = append(toClose, id)
			} else {
				refused = append(refused, id)
			}
			continue
		}
		target, err := r.e.cfg.Agents.GetAgent(ctx, id)
		if err != nil || target.ParentID != r.agent.ID {
			refused = append(refused, id)
			continue
		}
		if target.Status == domain.AgentClosed {
			already = append(already, id)
			continue
		}
		toClose = append(toClose, id)
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("child_ids is required: list the ids returned by spawn")
	}
	if len(refused) > 0 {
		return nil, fmt.Errorf("not your children, so not closed: %s", strings.Join(refused, ", "))
	}
	if len(toClose) > 0 {
		// the subtrees close with this call's result (model.md §7.2)
		r.b.stageWith(call, func(s *effects) { s.sends = append(s.sends, domain.TerminateSends(toClose)...) })
		r.b.audit(map[string]any{"event": "children.closed", "ids": toClose})
	}
	out := map[string]any{"closed": emptyIfNil(toClose)}
	if len(already) > 0 {
		out["already_closed"] = already
	}
	return mustJSON(out), nil
}

// emptyIfNil returns ids, or [] so the model sees an empty list rather
// than null.
func emptyIfNil(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// joinResult is a join call's result: what the agent waits for in total
// (the pending join, this turn's joins, and own, the call's own bucket when it
// has not merged yet) and until when, with the call's own note.
func (r *run) joinResult(own *joinStage) json.RawMessage {
	r.b.mu.Lock()
	j, _, _, _ := r.effectiveJoin(own)
	var staged effects
	staged.addJoin(r.b.staged.join)
	r.b.mu.Unlock()
	staged.addJoin(own)
	// each child as the model named it this turn; a child of a pending join
	// named in an earlier turn by its id
	waiting := make([]string, len(j.Children))
	for i, id := range j.Children {
		waiting[i] = id
		if st := staged.join; st != nil && st.named[id] != "" {
			waiting[i] = st.named[id]
		}
	}
	out := map[string]any{"waiting": waiting, "deadline": j.Deadline.UTC().Format(time.RFC3339)}
	if own != nil && own.note != "" {
		out["note"] = own.note
	}
	return mustJSON(out)
}

// noteConsumed records what a batch of messages means for a pending join:
// which joined children reported and whether the join's deadline wake
// fired. Called before the model sees them.
func (r *run) noteConsumed(msgs []domain.Message) {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	if r.kids.reported == nil {
		r.kids.reported = map[string]bool{}
	}
	for _, m := range msgs {
		switch {
		case domain.IsChildHeld(m):
			// a child holding a call for its parent has not reported or failed
		case (m.Kind == domain.KindChildReport || m.Kind == domain.KindChildEvent) && m.FromAgent != "":
			// a child's event satisfies a join as a failure (§7.3a)
			if !r.kids.reported[m.FromAgent] {
				r.kids.reports = append(r.kids.reports, m.FromAgent)
			}
			r.kids.reported[m.FromAgent] = true
			if closedChildEvent(m) {
				// the child will not report again; its row's own status
				// already says "closed" (childLine), so the durable set at
				// state.children drops it instead of growing forever.
				r.b.staged.childrenCleared = append(r.b.staged.childrenCleared, m.FromAgent)
			}
		case domain.IsJoinTimeout(m):
			r.kids.timedOut = true
		}
	}
}

// closedChildEvent reports whether m is a child_event naming the closed
// transition (model.md §7.3a): the child will not report again.
func closedChildEvent(m domain.Message) bool {
	if m.Kind != domain.KindChildEvent {
		return false
	}
	var ev domain.ChildEvent
	if json.Unmarshal(m.Payload, &ev) != nil {
		return false
	}
	return ev.Event == domain.ChildEventClosed
}

// closedAfterReport is the indices of msgs that are a `closed` child_event
// of a child that had already reported (model.md §7.3a): in the durable set
// at state.children, in this activation's loaded history, earlier in this
// activation (r.kids.reported), or by a child_report earlier in msgs. Such a
// close has nothing for the model to hear. A close of a child that never
// reported, and a parked or failed event, are not in it: the model needs
// to react to those. Called before noteConsumed marks msgs.
func (r *run) closedAfterReport(msgs []domain.Message) map[int]bool {
	out := map[int]bool{}
	var history map[string]int64
	inBatch := map[string]bool{}
	for i, m := range msgs {
		if m.Kind == domain.KindChildReport && m.FromAgent != "" {
			inBatch[m.FromAgent] = true
			continue
		}
		if m.FromAgent == "" || !closedChildEvent(m) {
			continue
		}
		reported := inBatch[m.FromAgent] || r.reportedThisTurn(m.FromAgent)
		if !reported {
			if cs, ok := domain.ChildrenOf(r.b.state); ok {
				_, reported = cs.Reported[m.FromAgent]
			}
		}
		if !reported {
			if history == nil {
				history = r.historyReported()
			}
			_, reported = history[m.FromAgent]
		}
		if reported {
			out[i] = true
		}
	}
	return out
}

// reportedThisTurn reports whether this activation's own consumed batch
// included a report or terminal event from id (noteConsumed).
func (r *run) reportedThisTurn(id string) bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	return r.kids.reported[id]
}

// historyReported is every child_report or child_event this activation's
// loaded history carries, each at the epoch it was journaled: a durable
// record from before state.children existed (or one this turn's own
// finish has not written back yet). r.conv.history and r.conv.epochs are filled by
// loadHistory/settleHistory before any tool runs and are not touched
// again this turn, so no lock is needed to read them here.
func (r *run) historyReported() map[string]int64 {
	out := map[string]int64{}
	for i, it := range r.conv.history {
		if it.Arbor == nil || it.Arbor.From == "" {
			continue
		}
		switch domain.MessageKind(it.Arbor.Kind) {
		case domain.KindChildReport, domain.KindChildEvent:
			if i < len(r.conv.epochs) {
				out[it.Arbor.From] = r.conv.epochs[i]
			}
		}
	}
	return out
}

// childReportEpoch is the epoch at which id's report (or terminal event)
// is known, in order: the durable set at state.children (committed by an
// earlier activation), this activation's own loaded history (a record
// from before state.children existed), then this turn's own consumed
// batch (r.kids.reported, at the current epoch). ok is false when none of them
// knows of it.
func (r *run) childReportEpoch(id string) (int64, bool) {
	if cs, ok := domain.ChildrenOf(r.b.state); ok {
		if epoch, ok2 := cs.Reported[id]; ok2 {
			return epoch, true
		}
	}
	if epoch, ok := r.historyReported()[id]; ok {
		return epoch, true
	}
	if r.reportedThisTurn(id) {
		return r.agent.Epoch, true
	}
	return 0, false
}

// applyChildrenChanges merges this turn's newly reported children
// (r.kids.reported) and any cleared entries (send to a child, or a closed
// child_event noteConsumed saw, staged at r.b.staged.childrenCleared) into
// the durable set at state.children. Returns whether it changed. Callers
// hold r.b.mu.
func (r *run) applyChildrenChanges() bool {
	cs, _ := domain.ChildrenOf(r.b.state)
	reported := make(map[string]int64, len(cs.Reported))
	for id, epoch := range cs.Reported {
		reported[id] = epoch
	}
	changed := false
	for id, ok := range r.kids.reported {
		if !ok {
			continue
		}
		if _, present := reported[id]; !present {
			reported[id] = r.agent.Epoch
			changed = true
		}
	}
	for _, id := range r.b.staged.childrenCleared {
		if _, present := reported[id]; present {
			delete(reported, id)
			changed = true
		}
	}
	if !changed {
		return false
	}
	if len(reported) == 0 {
		r.b.state = domain.WithChildren(r.b.state, nil)
	} else {
		r.b.state = domain.WithChildren(r.b.state, &domain.ChildrenState{Reported: reported})
	}
	return true
}

// dropStaleJoinWakes removes deadline wakes of joins that are no longer
// pending (met and cleared before their deadline), and every held call's
// answer and timeout wake: the turn reads those before the batch
// (answerHeld), and one that answers nothing pending is stale.
func (r *run) dropStaleJoinWakes(msgs []domain.Message) []domain.Message {
	out := msgs[:0:0]
	for _, m := range msgs {
		if domain.StaleJoinWake(r.b.state, m) || isHeldMessage(m) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// joinPasses reports whether a batch passes under a pending join
// (docs/2026-10-04-design-agent.md decision 1: waiting is the behavior's;
// domain.JoinPasses).
func (r *run) joinPasses(msgs []domain.Message) bool { return domain.JoinPasses(r.b.state, msgs) }

// effectiveJoin is the join as of now: the pending one pruned by this
// turn's reports (cleared when it timed out or was met), extended by this
// turn's join calls (r.b.staged.join and own, a call's bucket not merged yet):
// children unioned, the later deadline kept. moved says the join needs a
// new id and wake (a new join, a pending one pushed later, or one that
// gained children: the wake names the children it waits on, which is what
// the wake policy reads, domain.JoinedChildren): the old wake then arrives
// stale. Callers hold r.b.mu.
func (r *run) effectiveJoin(own *joinStage) (join domain.JoinState, pending, changed, moved bool) {
	join, pending = domain.JoinOf(r.b.state)
	if pending {
		if r.kids.timedOut {
			join, pending, changed = domain.JoinState{}, false, true
		} else if len(r.kids.reports) > 0 {
			kept := join.Children[:0:0]
			for _, c := range join.Children {
				if !contains(r.kids.reports, c) {
					kept = append(kept, c)
				}
			}
			if len(kept) != len(join.Children) {
				join.Children, changed = kept, true
				pending = len(kept) > 0
			}
		}
	}
	var staged effects
	staged.addJoin(r.b.staged.join)
	staged.addJoin(own)
	st := staged.join
	if st == nil {
		return join, pending, changed, false
	}
	if !pending {
		return domain.JoinState{Children: st.children, Deadline: st.deadline}, true, true, true
	}
	before := len(join.Children)
	join.Children = union(join.Children, st.children)
	moved = len(join.Children) > before
	if st.deadline.After(join.Deadline) {
		join.Deadline, moved = st.deadline, true
	}
	return join, true, true, moved
}

// joinState settles the agent's state after this turn's reports and joins;
// false when nothing changed (the first end-of-turn stage: it stages the
// join's wake and status event). A join whose deadline is new gets its id
// and its one deadline wake here, and a join call's status note becomes a
// `status` outbox event. It also merges this turn's children changes
// (applyChildrenChanges) into state.children, so a report consumed with
// no join pending still commits durably.
func (r *run) joinState() bool {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	before, _ := domain.JoinOf(r.b.state)
	join, pending, changed, moved := r.effectiveJoin(nil)
	childrenChanged := r.applyChildrenChanges()
	if !changed && !childrenChanged {
		return false
	}
	if changed {
		if !pending || moved {
			// met, timed out or moved to a new wake: the join's wake could
			// only arrive stale (a timed-out one is consumed: nothing)
			r.b.withdrawLocked(before.Wake)
		}
		var j *domain.JoinState
		if pending {
			if moved {
				r.stageJoinWake(&join, r.b.staged.join.timeout)
			}
			j = &join
			if st := r.b.staged.join; st != nil && st.message != "" {
				r.b.res.Send = append(r.b.res.Send, domain.Send{To: domain.ToOutside, Type: "status",
					Body: mustJSON(map[string]any{"text": st.message, "join": join.ID, "children": len(join.Children)})})
			}
		}
		r.b.state = domain.WithJoin(r.b.state, j)
	}
	return true
}

// stageJoinWake gives the join a new id and stages its deadline wake,
// whose id the join keeps (JoinState.Wake).
// Callers hold r.b.mu.
func (r *run) stageJoinWake(join *domain.JoinState, timeout time.Duration) {
	self := r.agent
	join.ID = r.e.cfg.IDs.NewID()
	join.Wake = r.e.cfg.IDs.NewID() // withdrawn by the step that meets or moves the join
	r.b.staged.sends = append(r.b.staged.sends, domain.MessageSend(domain.Message{
		ID: join.Wake, SessionID: self.SessionID, ToAgent: self.ID, FromAgent: self.ID, Kind: domain.KindWake,
		Payload: mustJSON(domain.JoinWakePayload{
			Kind: domain.WakeJoinTimeout, Join: join.ID, Children: append([]string(nil), join.Children...),
			Text: fmt.Sprintf("join timed out after %s; not every child has reported. Answer with what you have.", timeout),
		}),
		DeliverAt: join.Deadline, CreatedAt: r.e.cfg.Clock.Now(),
	}))
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// pinnedParams decodes the session's pinned params; a session with
// free-form (v1) params, or none, pins nothing.
func pinnedParams(s domain.Session) domain.SessionParams {
	var p domain.SessionParams
	_ = json.Unmarshal(s.Params, &p)
	return p
}

func copyModules(m map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		out[k] = append(json.RawMessage(nil), v...)
	}
	return out
}

// initialState is a template's initial_state, or {}.
func initialState(def domain.AgentDef) json.RawMessage {
	if len(def.InitialState) == 0 {
		return json.RawMessage(`{}`)
	}
	return append(json.RawMessage(nil), def.InitialState...)
}

// intakeStaleWakes keeps the batch less its stale wakes (an intake stage). A
// join's deadline wake is staged when the join is made; when every child
// reported first, the join was cleared and the wake arrives stale. It is
// dropped like a mid-turn one. An approval's answer and its timeout wake
// are the turn's (answerHeld), never the model's, and are dropped the same
// way.
func intakeStaleWakes(_ context.Context, r *run, in *intake) decision {
	in.kept = r.dropStaleJoinWakes(in.batch)
	return decision{}
}

// intakeNothingNew ends a turn whose batch was nothing but stale wakes and
// closes of children that had already reported (an intake stage): the model
// has nothing new to hear and would otherwise answer the same reports again.
// A `closed` child_event of a child that had already reported (model.md
// §7.3a, found by the soak rerun: an idle sweep's closes each ran the model
// for an unprompted reply) is consumed silently.
func intakeNothingNew(ctx context.Context, r *run, in *intake) decision {
	quiet := r.closedAfterReport(in.kept)
	if len(quiet) != len(in.kept) || len(in.batch) == 0 || len(r.conv.pending) != 0 || in.answered || in.waiting {
		return decision{}
	}
	for _, m := range in.batch {
		switch {
		case isHeldMessage(m):
			r.b.audit(map[string]any{"event": "approval.stale", "seq": m.Seq})
		case domain.IsJoinTimeout(m):
			r.b.audit(map[string]any{"event": "join.stale_wake", "seq": m.Seq, "join": domain.JoinWakeID(m)})
		}
	}
	r.consume(ctx, in.kept) // the closes: audited, their reported entries dropped
	return ended(r.finish(domain.ExitCompleted, ""))
}

// silentEvents is the indices of msgs that are a child_event of a child
// whose definition never reports (domain.AgentDef.Reports: a workspace)
// and that no pending join waits on: such a child owes no report, so its
// lifecycle (an idle close, a park) answers nothing the agent waits for.
func (r *run) silentEvents(msgs []domain.Message) map[int]bool {
	join, joined := domain.JoinOf(r.b.state)
	out := map[int]bool{}
	for i, m := range msgs {
		if domain.IsChildHeld(m) {
			// a hold is journaled for the agent's next real turn and starts
			// no model call by itself: no one in the model's loop answers it
			out[i] = true
			continue
		}
		if m.Kind != domain.KindChildEvent || m.FromAgent == "" || (joined && contains(join.Children, m.FromAgent)) {
			continue
		}
		var ev domain.ChildEvent
		if json.Unmarshal(m.Payload, &ev) != nil || !r.reportsNever(ev.Template) {
			continue
		}
		out[i] = true
	}
	return out
}

// intakeChildEvents passes a turn whose batch is nothing but the lifecycle
// events of children that owe no report (an intake stage): a workspace's
// (silentEvents), and a reported child's close (closedAfterReport). The
// workspace's events are journaled, so the agent's next real turn reads
// them in its context, and the model is not called: found by the fixer and
// extender stories, where a workspace's idle close woke the agent into a
// model call and a second, unasked reply. An event of a child still owed a
// report runs the turn, since that report will not come.
func intakeChildEvents(ctx context.Context, r *run, in *intake) decision {
	if !in.resuming || in.stop || len(in.kept) == 0 || len(r.conv.resumeSteps) != 0 || len(r.conv.pending) != 0 {
		return decision{}
	}
	silent := r.silentEvents(in.kept)
	if len(silent) == 0 {
		return decision{}
	}
	quiet := r.closedAfterReport(in.kept)
	for i := range in.kept {
		if !silent[i] && !quiet[i] {
			return decision{}
		}
	}
	for i, m := range in.kept {
		if silent[i] {
			r.b.audit(map[string]any{"event": "child.event_held", "child": m.FromAgent, "seq": m.Seq})
		}
	}
	r.consume(ctx, in.kept)
	if len(r.conv.pending) > 0 {
		if err := r.checkpoint(ctx, r.conv.pending, false); err != nil {
			return failed(err)
		}
		r.conv.pending = nil
	}
	return ended(r.passed())
}

// intakeJoinPasses says whether the batch passes under a pending join
// (docs/2026-10-04-design-agent.md decision 1; joinPasses), read before the batch is
// consumed: an intake stage.
func intakeJoinPasses(_ context.Context, r *run, in *intake) decision {
	in.passJoin = in.resuming && !in.stop && len(r.conv.resumeSteps) == 0 && len(r.conv.pending) == 0 && r.joinPasses(in.kept)
	return decision{}
}

// intakeJoinPass ends a turn whose batch passes under a pending join (an
// intake stage): the reports are consumed and journaled, the join is pruned
// by them, and the model is not called until the last joined child reports
// (or the join's deadline wake, or anything that is not a report, arrives).
func intakeJoinPass(ctx context.Context, r *run, in *intake) decision {
	if !in.passJoin {
		return decision{}
	}
	r.b.audit(map[string]any{"event": "join.pass", "reports": len(in.kept)})
	if len(r.conv.pending) > 0 {
		if err := r.checkpoint(ctx, r.conv.pending, false); err != nil {
			return failed(err)
		}
		r.conv.pending = nil
	}
	return ended(r.passed())
}
