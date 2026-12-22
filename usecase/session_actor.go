package usecase

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// view/topology/actors/{name} (docs/2026-11-08-design-console-views.md §5, §6.1 "An actor's
// page"): one actor whole, over the reads view/topology makes (the
// session read, the costs, the ledger's tail, the bindings). The actor as
// the tree's row, and what only its page shows: its urn, the step that
// spawned it, its turns, what waits on a human in it, its own spend after
// each of its steps and its own caps, its inbox and outbox, its bindings,
// its claim, its lifetime, its state, its ledger. A session reader reads
// it; the journal's parts (spend, the inbox's and outbox's rows, the
// state, the ledger, the claim) are a ledger reader's.

// ActorInbox is an actor's inbox: the messages delivered to it that no
// step has consumed in the tail (Waiting counts them), the roles its door
// refuses now and what it has refused.
type ActorInbox struct {
	Waiting  int                   `json:"waiting"`
	Messages []ActorInboxMessage   `json:"messages,omitempty"`
	Refuses  []string              `json:"refuses,omitempty"`
	Refused  *domain.InboxRefusals `json:"refused,omitempty"`
}

// ActorInboxMessage is one message waiting in an actor's inbox.
type ActorInboxMessage struct {
	Seq       int64           `json:"seq"`
	Kind      string          `json:"kind"`
	FromAgent string          `json:"from_agent,omitempty"`
	Speaker   *domain.Speaker `json:"speaker,omitempty"`
	At        time.Time       `json:"at"`
	// DueAt is a scheduled message's due time (later than At): a timer
	// waits in the inbox until then.
	DueAt *time.Time `json:"due_at,omitempty"`
}

// ActorOutbox is what an actor sent in the tail, by kind (messages to
// actors and outbox entries alike), since the tail's oldest row.
type ActorOutbox struct {
	ByKind map[string]int `json:"by_kind"`
	Since  *time.Time     `json:"since,omitempty"`
}

// ActorBindings is the bindings touching an actor: its parent and the
// entry types it reports to it, its children, the peer edges and the
// subscriptions it is on either end of.
type ActorBindings struct {
	Parent        *ActorParent   `json:"parent,omitempty"`
	Children      []string       `json:"children"`
	Peers         []TopologyEdge `json:"peers"`
	Subscriptions []TopologyEdge `json:"subscriptions"`
}

// ActorParent is an actor's parent and what of it the parent hears (its
// spawn binding's types; none: every entry).
type ActorParent struct {
	ID    string   `json:"id"`
	Hears []string `json:"hears"`
}

// ActorClaim is an actor's claim: the node holding its lease, the epoch,
// when the lease lapses, whether it is live now.
type ActorClaim struct {
	Holder    string     `json:"holder,omitempty"`
	Epoch     int64      `json:"epoch"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Live      bool       `json:"live"`
}

// ActorLifetime is an actor's lifetime: its wake policy's bounds and the
// instant it ends.
type ActorLifetime struct {
	Max           domain.Duration    `json:"max"`
	Idle          domain.Duration    `json:"idle,omitempty"`
	OnCrash       domain.CrashPolicy `json:"on_crash"`
	MaxRetries    int                `json:"max_retries"`
	RetryWakes    int                `json:"retry_wakes"`
	MaxLifetimeAt *time.Time         `json:"max_lifetime_at,omitempty"`
}

// ActorStateDoc is an actor's state document with the release and the
// step that wrote it (the step when the tail holds it).
type ActorStateDoc struct {
	Document json.RawMessage `json:"document"`
	Release  string          `json:"release,omitempty"`
	Step     int64           `json:"step,omitempty"`
}

// ActorLedger is an actor's ledger in the tail: the cost of its steps,
// how many, how many held and failed, its newest twenty steps as
// view/ledger's rows; and Totals, its whole life's counts.
type ActorLedger struct {
	CostMicros int64             `json:"cost_micros"`
	Steps      int               `json:"steps"`
	Held       int               `json:"held"`
	Failed     int               `json:"failed"`
	Recent     []LedgerRow       `json:"recent"`
	Totals     ActorLedgerTotals `json:"totals"`
}

// ActorLedgerTotals are an actor's whole life's counts, as its row keeps
// them: Entries every row its steps wrote (what they consumed, the steps,
// what they sent: its own ledger's head, domain.Agent.LedgerHead), Steps
// its committed steps (its meter's).
type ActorLedgerTotals struct {
	Entries int64 `json:"entries"`
	Steps   int64 `json:"steps"`
}

// ActorMemory is the memory notes an actor sees, widest first (the memory
// module's visibility rule: its session's, its partition's, the app's,
// among all or among it).
type ActorMemory struct {
	Notes []ActorNote `json:"notes"`
}

// ActorNote is one memory note: its key, its scope (<across>/<among>),
// its owner, what it says, who wrote it last, how many writes it has had.
type ActorNote struct {
	Key         string    `json:"key"`
	Scope       string    `json:"scope"`
	Owner       string    `json:"owner,omitempty"`
	Description string    `json:"description,omitempty"`
	Text        string    `json:"text"`
	By          string    `json:"by,omitempty"`
	Version     int64     `json:"version"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ActorSpawned is the step that spawned an actor (when the tail holds
// it) and when.
type ActorSpawned struct {
	Step int64     `json:"step,omitempty"`
	At   time.Time `json:"at"`
}

// ActorTurns is an actor's turn count and how many failed.
type ActorTurns struct {
	Count  int `json:"count"`
	Failed int `json:"failed"`
}

// ActorCorrespondent is an actor the page's actor sent to or heard from
// in the tail: its id, its name, how many messages.
type ActorCorrespondent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Messages int    `json:"messages"`
}

// ActorCorrespondents is who the actor sent to and heard from in the
// tail, most messages first.
type ActorCorrespondents struct {
	SentTo    []ActorCorrespondent `json:"sent_to"`
	HeardFrom []ActorCorrespondent `json:"heard_from"`
}

// SessionActorView is view/topology/actors/{name}.
type SessionActorView struct {
	AsOf     time.Time        `json:"as_of"`
	Head     SessionHead      `json:"head"`
	Labels   []SessionLabel   `json:"labels"`
	Steps    *SessionSteps    `json:"steps,omitempty"`
	Spend    *SessionSpend    `json:"spend,omitempty"` // the session's: its money cap and mode
	Actor    SessionActor     `json:"actor"`
	URN      string           `json:"definition_urn"`
	Spawned  ActorSpawned     `json:"spawned"`
	Turns    ActorTurns       `json:"turns"`
	Needs    []SessionNeed    `json:"needs"`
	Series   []int64          `json:"series,omitempty"` // its own spend after each of its steps in the tail
	Caps     []domain.CapLine `json:"caps,omitempty"`
	Inbox    *ActorInbox      `json:"inbox,omitempty"`
	Outbox   *ActorOutbox     `json:"outbox,omitempty"`
	Bindings ActorBindings    `json:"bindings"`
	Claim    *ActorClaim      `json:"claim,omitempty"`
	Lifetime ActorLifetime    `json:"lifetime"`
	State    *ActorStateDoc   `json:"state,omitempty"`
	Ledger   *ActorLedger     `json:"ledger,omitempty"`
	Memory   *ActorMemory     `json:"memory,omitempty"` // a ledger reader's, when the memory module is wired
	// Names is every actor of the session by id: the name of each id the
	// page names (its parent, children, edges, senders, the ledger's rows).
	Names map[string]string `json:"names"`
	// Roster is the actors in tree order with their kinds (S4);
	// Participants the session's, as view/overview reads them (S1).
	Roster       []RosterActor        `json:"roster"`
	Participants []SessionParticipant `json:"participants"`
	// Correspondents is who it sent to and heard from in the tail; a
	// ledger reader's.
	Correspondents *ActorCorrespondents `json:"correspondents,omitempty"`
}

// Actor runs view/topology/actors/{name} for the caller: name is the
// actor's id or its display name.
func (u SessionViews) Actor(ctx context.Context, c domain.Caller, name string) (SessionActorView, error) {
	r, err := u.read(ctx, c)
	if err != nil {
		return SessionActorView{}, err
	}
	var a domain.Agent
	for _, x := range r.get.Agents {
		if x.ID == name || x.DisplayName() == name {
			a = x
			break
		}
	}
	if a.ID == "" {
		return SessionActorView{}, domain.NotFound("actor", name)
	}
	var row SessionActor
	for _, x := range r.actors(true) {
		if x.ID == a.ID {
			row = x
		}
	}
	out := SessionActorView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: r.stepsOf(), Actor: row, URN: a.DefinitionURN,
		Spawned: ActorSpawned{At: a.CreatedAt}, Turns: ActorTurns{Count: a.TurnCount, Failed: a.FailedTurns}, Needs: []SessionNeed{}, Names: map[string]string{}}
	for _, x := range r.get.Agents {
		out.Names[x.ID] = x.DisplayName()
	}
	out.Roster, out.Participants = r.roster(), r.participants()
	for _, n := range r.needs() {
		if n.Agent == a.ID {
			out.Needs = append(out.Needs, n)
		}
	}
	if err := u.Answers.State(ctx, r.get.Agents, out.Needs); err != nil {
		return SessionActorView{}, err
	}
	life, _ := domain.LifetimeOf(a)
	out.Lifetime = ActorLifetime{Max: life.Max, Idle: life.Idle, OnCrash: life.OnCrash, MaxRetries: life.MaxRetries, RetryWakes: life.RetryWakes}
	if !a.MaxLifetimeAt.IsZero() {
		at := a.MaxLifetimeAt
		out.Lifetime.MaxLifetimeAt = &at
	}
	if out.Bindings, err = r.actorBindings(ctx, u.Bindings, a); err != nil {
		return SessionActorView{}, err
	}
	if r.costs == nil {
		return out, nil
	}

	// the journal's parts
	if sp := r.spend(); sp != nil {
		lines := []domain.CapLine{}
		for _, l := range sp.CapLines {
			switch {
			case l.Kind == domain.CapLineMoney:
				lines = append(lines, l)
			case l.Scope == a.ID:
				out.Caps = append(out.Caps, l)
			}
		}
		out.Spend = &SessionSpend{SpentMicros: sp.SpentMicros, BudgetMicros: sp.BudgetMicros, Series: []int64{}, Mode: sp.Mode, OnExhausted: sp.OnExhausted, CapLines: lines}
	}
	if out.Caps == nil {
		out.Caps = []domain.CapLine{}
	}
	out.Claim = &ActorClaim{Holder: a.LeaseHolder, Epoch: a.Epoch, ExpiresAt: a.LeaseExpiresAt, Live: a.LeaseLive(r.now)}
	out.Inbox = r.inboxOf(a, true)
	out.Outbox = &ActorOutbox{ByKind: map[string]int{}}
	if len(r.tail) > 0 {
		since := r.tail[0].At
		out.Outbox.Since = &since
	}
	led := &ActorLedger{Recent: []LedgerRow{}, Totals: ActorLedgerTotals{Entries: a.LedgerHead, Steps: a.Meter.Get(domain.CounterSteps)}}
	var own []int64
	var lastFinal int64
	for _, e := range r.tail {
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil && e.Step.AgentID == a.ID:
			cost := e.Step.Meter.Get(domain.CounterCostMicros)
			led.CostMicros += cost
			led.Steps++
			own = append(own, led.CostMicros)
			if e.Step.Final {
				lastFinal = r.steps[e.Pos]
			}
		case (e.Entry == "message" || e.Entry == "outbox") && e.FromAgent == a.ID:
			out.Outbox.ByKind[e.Kind]++
		}
	}
	// its own spend after each of its steps, ending at what it spent
	if row.Spend != nil {
		base := row.Spend.OwnMicros - led.CostMicros
		for i := range own {
			own[i] += base
		}
	}
	out.Series = own
	if out.Series == nil {
		out.Series = []int64{}
	}
	heldCalls := map[string]bool{} // a hold is marked on its call's row and on the step that staged it
	for _, lr := range r.ledgerRows(r.tail, r.steps) {
		if lr.Agent != a.ID {
			continue
		}
		for _, m := range lr.Marks {
			switch m.Kind {
			case "held":
				if m.CallID == "" || !heldCalls[m.CallID] {
					led.Held++
				}
				heldCalls[m.CallID] = true
			case "failed":
				led.Failed++
			}
		}
		led.Recent = append(led.Recent, lr)
	}
	if n := len(led.Recent); n > 20 {
		led.Recent = led.Recent[n-20:]
	}
	out.Ledger = led
	out.Correspondents = r.correspondents(a.ID)
	if spawn := r.spawnStep(a.ID); spawn > 0 {
		out.Spawned.Step = spawn
	}
	doc := a.State
	if len(doc) == 0 {
		doc = json.RawMessage(`null`)
	}
	out.State = &ActorStateDoc{Document: doc, Release: a.StateRelease, Step: lastFinal}
	if u.Notes != nil {
		notes, err := u.Notes(ctx, r.get.Session, a)
		if err != nil {
			return SessionActorView{}, err
		}
		if notes != nil { // nil: the app uses no memory
			out.Memory = &ActorMemory{Notes: notes}
		}
	}
	return out, nil
}

// correspondents is who id sent messages to and heard messages from in
// the tail, most messages first, then by name.
func (r sessionRead) correspondents(id string) *ActorCorrespondents {
	sent, heard := map[string]int{}, map[string]int{}
	for _, e := range r.tail {
		if e.Entry != "message" || e.FromAgent == "" || e.ToAgent == "" || e.FromAgent == e.ToAgent {
			continue
		}
		switch id {
		case e.FromAgent:
			sent[e.ToAgent]++
		case e.ToAgent:
			heard[e.FromAgent]++
		}
	}
	list := func(by map[string]int) []ActorCorrespondent {
		out := []ActorCorrespondent{}
		for x, n := range by {
			name := r.byID[x].DisplayName()
			if name == "" {
				name = x
			}
			out = append(out, ActorCorrespondent{ID: x, Name: name, Messages: n})
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Messages != out[j].Messages {
				return out[i].Messages > out[j].Messages
			}
			return out[i].Name < out[j].Name
		})
		return out
	}
	return &ActorCorrespondents{SentTo: list(sent), HeardFrom: list(heard)}
}

// inboxOf is an actor's inbox in the tail: the messages delivered to it
// that no row of the tail consumed (messages adds them, else only the
// count), and its door's control.
func (r sessionRead) inboxOf(a domain.Agent, messages bool) *ActorInbox {
	processed := map[int64]bool{}
	for _, e := range r.tail {
		if (e.Entry == "processed" || e.Entry == domain.EntryWithdrawn) && e.ToAgent == a.ID {
			processed[e.Seq] = true // consumed, or withdrawn by its sender
		}
	}
	in := &ActorInbox{}
	for _, e := range r.tail {
		if e.Entry == "message" && e.ToAgent == a.ID && !processed[e.Seq] {
			in.Waiting++
			if messages {
				in.Messages = append(in.Messages, ActorInboxMessage{Seq: e.Seq, Kind: e.Kind, FromAgent: e.FromAgent, Speaker: e.Speaker, At: e.At, DueAt: e.DeliverAt})
			}
		}
	}
	if messages {
		if in.Messages == nil {
			in.Messages = []ActorInboxMessage{}
		}
		if ctl := domain.InboxOf(a); ctl != nil {
			in.Refuses, in.Refused = ctl.Refuse, ctl.Refused
		}
		if in.Refuses == nil {
			in.Refuses = []string{}
		}
	}
	return in
}

// spawnStep is the session step whose write spawned id, when the tail
// holds it.
func (r sessionRead) spawnStep(id string) int64 {
	var cur int64
	for _, e := range r.tail {
		switch {
		case e.Entry == domain.EntryStep:
			cur = r.steps[e.Pos]
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventSpawn:
			var p struct {
				Child string `json:"child"`
			}
			if json.Unmarshal(e.Payload, &p) == nil && p.Child == id {
				return cur
			}
		}
		if e.ForkPoint {
			cur = 0
		}
	}
	return 0
}

// actorBindings is the bindings touching a: its parent's spawn binding,
// its children, the peer edges and the subscriptions it is an end of.
func (r sessionRead) actorBindings(ctx context.Context, bindings func(context.Context, string) ([]domain.Binding, error), a domain.Agent) (ActorBindings, error) {
	out := ActorBindings{Children: []string{}, Peers: []TopologyEdge{}, Subscriptions: []TopologyEdge{}}
	for _, x := range r.get.Agents {
		if x.ParentID == a.ID {
			out.Children = append(out.Children, x.ID)
		}
	}
	edges, err := r.edges(ctx, bindings)
	if err != nil {
		return out, err
	}
	for _, e := range edges {
		if e.From != a.ID && e.To != a.ID {
			continue
		}
		if e.Kind == "peer" {
			out.Peers = append(out.Peers, e)
		} else {
			out.Subscriptions = append(out.Subscriptions, e)
		}
	}
	if a.ParentID == "" {
		return out, nil
	}
	out.Parent = &ActorParent{ID: a.ParentID, Hears: []string{}}
	if bindings != nil && r.costs != nil {
		bs, err := bindings(ctx, r.get.Session.ID)
		if err != nil {
			return out, err
		}
		for _, b := range bs {
			if b.Made == domain.MadeBySpawn && b.Source.Actor == a.ID && b.Target.Actor == a.ParentID {
				out.Parent.Hears = append(out.Parent.Hears, b.Types...)
			}
		}
	}
	sort.Strings(out.Parent.Hears)
	return out, nil
}
