package stress

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Kind is what an operation does.
type Kind string

// The operations of the world (Op). Each is a call (or two) of the kernel's
// interfaces with every argument fixed, so a trace replays without the
// generator and a shrunk trace replays the same way.
const (
	OpCreate    Kind = "create"    // CreateSession: roots, boots, bindings, a participant
	OpPost      Kind = "post"      // InsertMessage from outside, or from an actor (the address rule)
	OpClaim     Kind = "claim"     // ClaimAgent
	OpClaimDue  Kind = "claimdue"  // ClaimDue
	OpCommit    Kind = "commit"    // CommitStep
	OpRelease   Kind = "release"   // ReleaseLease
	OpRenew     Kind = "renew"     // RenewLeases
	OpTerminate Kind = "terminate" // TerminateSubtree
	OpKill      Kind = "kill"      // KillSubtree
	OpEnd       Kind = "end"       // TerminateSession
	OpSweep     Kind = "sweep"     // Sweep
	OpDelete    Kind = "delete"    // DeleteSession
	OpFork      Kind = "fork"      // ForkSession
	OpCaps      Kind = "caps"      // SetCaps
	OpJoin      Kind = "join"      // JoinParticipant
	OpLeave     Kind = "leave"     // LeaveParticipant
	OpIdentify  Kind = "identify"  // IdentifyParticipant
	OpPump      Kind = "pump"      // StreamBacklog, then MarkDelivered of the first N
	OpFact      Kind = "fact"      // AppendEvents
	OpArchive   Kind = "archive"   // SessionSnapshot for the head, then ArchiveSession (and, with Import, ImportSession of what the read held)
	OpOwed      Kind = "owed"      // OwedLifecycleCalls, then AckLifecycleCall of the first Max (the module host's delivery)
	OpCrash     Kind = "crash"     // a node vanishes: nothing reaches the store (a marker)
	OpAdvance   Kind = "advance"   // AdvanceClock
)

// Op is one operation, fully specified.
type Op struct {
	Kind Kind      `json:"kind"`
	At   time.Time `json:"at"` // the now it runs at
	Node string    `json:"node,omitempty"`
	// Illegal names the refusal the generator meant (a class in
	// illegalClasses); "" for a legal operation. The model, not this
	// label, decides what happens: the label is for reading a trace.
	Illegal string `json:"illegal,omitempty"`

	Session string               `json:"session,omitempty"`
	Agent   string               `json:"agent,omitempty"`
	Epoch   int64                `json:"epoch,omitempty"`
	Limit   int                  `json:"limit,omitempty"`
	Agents  []string             `json:"agents,omitempty"`
	Message *domain.Message      `json:"message,omitempty"`
	Commit  *domain.StepCommit   `json:"commit,omitempty"`
	Caps    []domain.Cap         `json:"caps,omitempty"`
	Fork    *domain.ForkCmd      `json:"fork,omitempty"`
	Create  *Create              `json:"create,omitempty"`
	Person  *domain.Participant  `json:"person,omitempty"`
	Events  []domain.LedgerEvent `json:"events,omitempty"`
	Max     int                  `json:"max,omitempty"`
	// Ref is an archive's ref (OpArchive). Stale archives at a head one
	// short of the one read; Late appends a fact between the read and the
	// archive (a module's failed lifecycle call): both are refused
	// (conflict.archive_stale).
	Ref   string `json:"ref,omitempty"`
	Stale bool   `json:"stale,omitempty"`
	Late  bool   `json:"late,omitempty"`
	// Import, on an archive, is the id of a session the archive is then
	// imported as (ImportSession of the session as the archive's read held
	// it, each actor and binding renamed <id>~<Import>), when the archive
	// stands.
	Import string `json:"import,omitempty"`
	// By is how far an advance moves the session's clock (OpAdvance).
	By time.Duration `json:"by,omitempty"`
	// Again acknowledges the first owed call a second time (OpOwed): an
	// acknowledgment is idempotent.
	Again bool `json:"again,omitempty"`
}

// Create is a CreateSession's arguments.
type Create struct {
	Session  domain.Session   `json:"session"`
	Roots    []domain.Agent   `json:"roots"`
	Boots    []domain.Message `json:"boots"`
	Bindings []domain.Binding `json:"bindings"`
}

// TTL is the lease every claim takes.
const TTL = 30 * time.Second

// Result is what an operation returned, in a form two kernels agree on
// once normalized (NormalizeResult).
type Result struct {
	Code        string               `json:"code,omitempty"` // the error's code; "" for none
	Seq         int64                `json:"seq,omitempty"`
	Won         bool                 `json:"won,omitempty"`
	Claims      []domain.Claim       `json:"claims,omitempty"`
	Renewed     []string             `json:"renewed,omitempty"`
	N           int                  `json:"n,omitempty"`
	Deleted     bool                 `json:"deleted,omitempty"`
	Participant *domain.Participant  `json:"participant,omitempty"`
	Session     *domain.Session      `json:"session,omitempty"`
	Backlog     []domain.StreamEntry `json:"backlog,omitempty"`
	MarkCode    string               `json:"mark_code,omitempty"`
	// Owed is the owed lifecycle calls an OpOwed listed; Acked their
	// ids it acknowledged (the run's record of what is owed no more).
	Owed  []domain.LifecycleCall `json:"owed,omitempty"`
	Acked []int64                `json:"acked,omitempty"`
	// ImportCode is an archive's import's error code, and Imported the
	// session it made (OpArchive with Import); Offset an advance's clock
	// offset after it (its N the messages it made due).
	ImportCode string          `json:"import_code,omitempty"`
	Imported   *domain.Session `json:"imported,omitempty"`
	Offset     time.Duration   `json:"offset,omitempty"`
}

// Refused says the operation was refused: it must have changed nothing.
func (r Result) Refused() bool { return r.Code != "" }

func code(err error) string {
	if err == nil {
		return ""
	}
	return domain.CodeOf(err)
}

// Exec runs op on s. On the model it also counts the refusal class the
// operation was meant to make (cover.go, Model.coverRefusal).
func Exec(ctx context.Context, s Store, op Op) Result {
	r := exec(ctx, s, op)
	if m, ok := s.(*Model); ok {
		m.coverRefusal(op, r)
	}
	return r
}

func exec(ctx context.Context, s Store, op Op) Result {
	now := op.At
	switch op.Kind {
	case OpCreate:
		c := op.Create
		return Result{Code: code(s.CreateSession(ctx, c.Session, c.Roots, c.Boots, c.Bindings))}
	case OpPost:
		seq, _, err := s.InsertMessage(ctx, *op.Message, now)
		return Result{Code: code(err), Seq: seq}
	case OpClaim:
		c, won, err := s.ClaimAgent(ctx, op.Agent, op.Node, TTL, now)
		r := Result{Code: code(err), Won: won}
		if won {
			r.Claims = []domain.Claim{c}
		}
		return r
	case OpClaimDue:
		cs, err := s.ClaimDue(ctx, op.Node, TTL, op.Limit, now)
		sort.Slice(cs, func(i, j int) bool { return cs[i].Agent.ID < cs[j].Agent.ID })
		return Result{Code: code(err), Claims: cs}
	case OpCommit:
		return Result{Code: code(s.CommitStep(ctx, *op.Commit, now))}
	case OpRelease:
		return Result{Code: code(s.ReleaseLease(ctx, op.Agent, op.Epoch))}
	case OpRenew:
		ids, err := s.RenewLeases(ctx, op.Node, op.Agents, TTL, now)
		return Result{Code: code(err), Renewed: ids}
	case OpTerminate:
		n, err := s.TerminateSubtree(ctx, op.Agent, now)
		return Result{Code: code(err), N: n}
	case OpKill:
		n, err := s.KillSubtree(ctx, op.Agent, now)
		return Result{Code: code(err), N: n}
	case OpEnd:
		n, err := s.TerminateSession(ctx, op.Session, now)
		return Result{Code: code(err), N: n}
	case OpSweep:
		res, err := s.Sweep(ctx, now)
		return Result{Code: code(err), N: res.Terminated}
	case OpDelete:
		ok, err := s.DeleteSession(ctx, op.Session)
		return Result{Code: code(err), Deleted: ok}
	case OpFork:
		ses, err := s.ForkSession(ctx, *op.Fork, now)
		r := Result{Code: code(err)}
		if err == nil {
			r.Session = &ses
		}
		return r
	case OpCaps:
		return Result{Code: code(s.SetCaps(ctx, op.Session, op.Agent, op.Caps))}
	case OpJoin:
		p, err := s.JoinParticipant(ctx, op.Session, *op.Person, op.Max)
		return participantResult(p, err)
	case OpLeave:
		p, err := s.LeaveParticipant(ctx, op.Session, op.Person.ID, now)
		return participantResult(p, err)
	case OpIdentify:
		p, err := s.IdentifyParticipant(ctx, op.Session, op.Person.ID, op.Person.Subject, op.Person.Audience, op.Person.Scopes, now)
		return participantResult(p, err)
	case OpPump:
		es, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: op.Session})
		r := Result{Code: code(err), Backlog: es}
		if err != nil {
			return r
		}
		for i, e := range es {
			if i >= op.Limit {
				break
			}
			if err := s.MarkDelivered(ctx, e.Binding, e.Pos, now); err != nil {
				r.MarkCode = code(err)
				break
			}
		}
		return r
	case OpFact:
		return Result{Code: code(s.AppendEvents(ctx, op.Session, op.Events, now))}
	case OpArchive:
		// the head is the store's own position: read it from the store
		q := domain.SnapshotQuery{SessionIDs: []string{op.Session}}
		if op.Import != "" {
			q.Ledger, q.Outside, q.Bindings = true, true, true
		}
		snap, err := domain.SessionSnapshotOf(ctx, s, q)
		if err != nil {
			return Result{Code: code(err)}
		}
		var arc domain.Archive
		if op.Import != "" {
			// what the archive file holds: the session as the read held it
			// (archiveFrom in the contract suite)
			arc = domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
			for _, a := range snap.Agents {
				own, err := s.ActorLedger(ctx, op.Session, a.ID, 0, 0, false)
				if err != nil {
					return Result{Code: code(err)}
				}
				arc.Index = append(arc.Index, domain.IndexRowsOf(a.ID, own)...)
			}
		}
		rec := domain.SessionArchive{Ref: op.Ref, Size: 1, Head: snap.Head, At: now}
		if op.Stale {
			rec.Head--
		}
		if op.Late && snap.Session.Status == domain.SessionClosed { // a late write lands on a closed session only
			if err := s.AppendEvents(ctx, op.Session, []domain.LedgerEvent{{Kind: domain.LedgerEventModuleFailed, Payload: json.RawMessage(`{"module":"m","call":"session_closed","error":"late"}`)}}, now); err != nil {
				return Result{Code: code(err)}
			}
		}
		if err := s.ArchiveSession(ctx, op.Session, rec); err != nil || op.Import == "" {
			return Result{Code: code(err)}
		}
		cmd := domain.ImportCmd{Archive: arc, NewID: op.Import, AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "u2"}
		for _, a := range arc.Actors {
			cmd.AgentIDs[a.ID] = a.ID + "~" + op.Import
		}
		for _, b := range arc.Bindings {
			cmd.BindingIDs[b.ID] = b.ID + "~" + op.Import
		}
		ses, err := s.ImportSession(ctx, cmd, now)
		r := Result{ImportCode: code(err)}
		if err == nil {
			r.Imported = &ses
		}
		return r
	case OpOwed:
		cs, err := s.OwedLifecycleCalls(ctx, op.Session, op.Limit)
		r := Result{Code: code(err), Owed: cs}
		if err != nil {
			return r
		}
		for i, c := range cs {
			if i >= op.Max {
				break
			}
			if err := s.AckLifecycleCall(ctx, c.Session, c.ID); err != nil {
				r.MarkCode = code(err)
				return r
			}
			r.Acked = append(r.Acked, c.ID)
		}
		if op.Again && len(r.Acked) > 0 {
			if err := s.AckLifecycleCall(ctx, cs[0].Session, r.Acked[0]); err != nil {
				r.MarkCode = code(err)
			}
		}
		return r
	case OpCrash:
		return Result{}
	case OpAdvance:
		adv, err := s.AdvanceClock(ctx, op.Session, op.By, now)
		return Result{Code: code(err), N: adv.Due, Offset: adv.Offset}
	}
	return Result{Code: "stress.unknown_op"}
}

func participantResult(p domain.Participant, err error) Result {
	r := Result{Code: code(err)}
	if err == nil {
		r.Participant = &p
	}
	return r
}

// NormalizeResult is r with positions normalized by p.
func NormalizeResult(r Result, p Positions) Result {
	r.Claims = mapSlice(r.Claims, p.Claim)
	r.Backlog = mapSlice(r.Backlog, p.Stream)
	r.Owed = mapSlice(r.Owed, p.LifecycleCall)
	r.Acked = nil // a store's own ids: Owed says which in order
	if r.Seq != 0 {
		r.Seq = p.Of(r.Seq)
	}
	if r.Session != nil {
		s := p.Session(*r.Session)
		r.Session = &s
	}
	if r.Imported != nil {
		s := p.Session(*r.Imported)
		r.Imported = &s
	}
	if r.Participant != nil {
		x := *r.Participant
		x.JoinedAt, x.LeftAt = tm(x.JoinedAt), tmp(x.LeftAt)
		r.Participant = &x
	}
	return r
}

// String is the op as one line of a trace.
func (o Op) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", o.At.Format("15:04:05.000"), o.Kind)
	if o.Illegal != "" {
		fmt.Fprintf(&b, "[illegal:%s]", o.Illegal)
	}
	if o.Node != "" {
		fmt.Fprintf(&b, " node=%s", o.Node)
	}
	if o.Session != "" {
		fmt.Fprintf(&b, " session=%s", o.Session)
	}
	if o.Agent != "" {
		fmt.Fprintf(&b, " agent=%s", o.Agent)
	}
	switch o.Kind {
	case OpClaimDue:
		fmt.Fprintf(&b, " limit=%d", o.Limit)
	case OpRelease:
		fmt.Fprintf(&b, " epoch=%d", o.Epoch)
	case OpRenew:
		fmt.Fprintf(&b, " agents=%v", o.Agents)
	case OpPost:
		m := o.Message
		fmt.Fprintf(&b, " %s→%s %s due=+%s", orOutside(m.FromAgent), m.ToAgent, m.Kind, m.DeliverAt.Sub(o.At))
	case OpCommit:
		b.WriteString(" " + commitString(*o.Commit, o.At))
	case OpCaps:
		fmt.Fprintf(&b, " %s", compact(o.Caps))
	case OpFork:
		fmt.Fprintf(&b, " from=%s at=%d new=%s", o.Fork.From, o.Fork.At, o.Fork.NewID)
	case OpJoin, OpLeave, OpIdentify:
		fmt.Fprintf(&b, " %s", compact(o.Person))
	case OpPump:
		fmt.Fprintf(&b, " mark=%d", o.Limit)
	case OpFact:
		fmt.Fprintf(&b, " %s", compact(o.Events))
	case OpArchive:
		fmt.Fprintf(&b, " ref=%s stale=%v late=%v", o.Ref, o.Stale, o.Late)
		if o.Import != "" {
			fmt.Fprintf(&b, " import=%s", o.Import)
		}
	case OpAdvance:
		fmt.Fprintf(&b, " by=%s", o.By)
	case OpOwed:
		fmt.Fprintf(&b, " limit=%d ack=%d again=%v", o.Limit, o.Max, o.Again)
	case OpCreate:
		var roots []string
		for _, r := range o.Create.Roots {
			roots = append(roots, r.ID)
		}
		fmt.Fprintf(&b, " %s roots=%v", o.Create.Session.ID, roots)
	}
	return b.String()
}

func orOutside(s string) string {
	if s == "" {
		return "outside"
	}
	return s
}

func compact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func commitString(c domain.StepCommit, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s e%d s%d", c.AgentID, c.Epoch, c.Step)
	o := c.Out
	if len(o.Withdraw) > 0 {
		fmt.Fprintf(&b, " withdraw=%v", o.Withdraw)
	}
	if len(o.Consumed) > 0 {
		fmt.Fprintf(&b, " consume=%v", o.Consumed)
	}
	for _, s := range o.Send {
		switch {
		case s.Spawn != nil:
			fmt.Fprintf(&b, " spawn(%s", s.To)
			if len(s.Grant) > 0 {
				fmt.Fprintf(&b, " grant=%v", s.Grant)
			}
			if len(s.Spawn.Agent.Caps) > 0 {
				fmt.Fprintf(&b, " caps=%s", compact(s.Spawn.Agent.Caps))
			}
			b.WriteString(")")
		default:
			fmt.Fprintf(&b, " send(%s %s", s.To, s.Type)
			if !s.At.IsZero() && s.At.After(now) {
				fmt.Fprintf(&b, " +%s", s.At.Sub(now))
			}
			if s.For != "" {
				fmt.Fprintf(&b, " for=%s", s.For)
			}
			if len(s.Grant) > 0 {
				fmt.Fprintf(&b, " grant=%v", s.Grant)
			}
			b.WriteString(")")
		}
	}
	for _, s := range o.Subscribe {
		fmt.Fprintf(&b, " subscribe(%s %s:%s desc=%v types=%v now=%v)", s.ID, s.Source.Kind, s.Source.Actor, s.Source.Descendants, s.Types, s.StartNow)
	}
	if len(o.Meter) > 0 {
		fmt.Fprintf(&b, " meter=%s", compact(o.Meter))
	}
	if len(o.Labels) > 0 {
		fmt.Fprintf(&b, " labels=%s", compact(o.Labels))
	}
	if o.Status != "" {
		fmt.Fprintf(&b, " status=%s", o.Status)
	}
	if o.Done {
		b.WriteString(" done")
	}
	return b.String()
}
