package usecase

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
)

// view/chat (docs/2026-11-08-design-console-views.md §6.1 "Session Chat"): the board's
// read, a ledger reader's (every actor's inbox and outbox is the journal;
// a participant's own chat stays the client's outbox read). The exposed
// roots with the roles their door refuses, the roles, the actors for the
// actor tile, the participants, and from one window of the ledger (paged
// from now backwards as view/ledger is) each root's conversation and each
// actor's inbox and outbox as items.

// ChatViewQuery selects a page of view/chat as LedgerViewQuery does a
// page of view/ledger: Limit steps (0: DefaultLedgerViewLimit; at most
// 1000) before the session step BeforeStep (0: the newest), whole writes.
type ChatViewQuery struct {
	BeforeStep int64
	Limit      int
}

// ChatDev is whether the node is a development node (the operator may act
// as another identity there).
type ChatDev struct {
	On bool `json:"on"`
}

// ChatYou is who reads the view.
type ChatYou struct {
	Subject  string          `json:"subject"`
	Audience domain.Audience `json:"audience"`
}

// ChatRole is a role of the session: who it admits, how one joins it,
// how many may hold it (0: no bound).
type ChatRole struct {
	Name   string                 `json:"name"`
	Admits []domain.Admit         `json:"admits"`
	Join   domain.ParticipantJoin `json:"join"`
	Max    int                    `json:"max,omitempty"`
}

// ChatRoot is an exposed root: its actor, kind, whether it is instanced,
// the roles its door refuses now, and the route a post to it takes.
type ChatRoot struct {
	Name      string   `json:"name"`
	Agent     string   `json:"agent,omitempty"` // a singleton's actor; "" an instanced root's
	Kind      string   `json:"kind"`
	Instanced bool     `json:"instanced"`
	Refuses   []string `json:"refuses"`
	Post      string   `json:"post"`
}

// ChatActor is an actor for the actor tile's picker.
type ChatActor struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Instanced bool   `json:"instanced"`
	Root      bool   `json:"root"`
	// ParentID is the actor that spawned it; omitted on a root, as the
	// other views' actors serve it
	ParentID string `json:"parent_id,omitempty"`
}

// ChatDetail is a quiet line's structure: a code and its reason.
type ChatDetail struct {
	Code   string `json:"code"`
	Reason string `json:"reason,omitempty"`
}

// ChatItem is one item of a conversation or a stream: what it is (said,
// reply, message, call, held, refused, failed, joined, left), the message
// or entry kind, the session step that consumed or wrote it, sender and
// addressee, the speaker, the text when the payload has one, the payload
// whole, a call's tool, a quiet line's detail.
type ChatItem struct {
	ID          string          `json:"id"`
	Pos         int64           `json:"pos"`
	At          time.Time       `json:"at"`
	What        string          `json:"what"`
	Kind        string          `json:"kind"`
	SessionStep int64           `json:"session_step,omitempty"`
	FromAgent   string          `json:"from_agent,omitempty"`
	ToAgent     string          `json:"to_agent,omitempty"`
	Speaker     *domain.Speaker `json:"speaker,omitempty"`
	Text        string          `json:"text,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Tool        string          `json:"tool,omitempty"`
	Detail      *ChatDetail     `json:"detail,omitempty"`
	// DeliverAt is a message's due time when it is later than its at (a
	// timer, a scheduled send).
	DeliverAt *time.Time `json:"deliver_at,omitempty"`
	// For is an outbox entry's audience (domain.EntryFor): one
	// participant's (participant:<id>), a role's (role:<name>), no one's
	// (@none); absent for every participant.
	For domain.EntryFor `json:"for,omitempty"`
}

// ChatConversation is a root's conversation, oldest first.
type ChatConversation struct {
	Root  string     `json:"root"`
	Agent string     `json:"agent"`
	Items []ChatItem `json:"items"`
}

// ChatStream is an actor's inbox and outbox, oldest first.
type ChatStream struct {
	Actor  string     `json:"actor"`
	Inbox  []ChatItem `json:"inbox"`
	Outbox []ChatItem `json:"outbox"`
}

// ChatNext is the next page's cursor.
type ChatNext = LedgerNext

// SessionChat is view/chat.
type SessionChat struct {
	AsOf          time.Time            `json:"as_of"`
	Head          SessionHead          `json:"head"`
	Labels        []SessionLabel       `json:"labels"`
	Steps         SessionSteps         `json:"steps"`
	Dev           ChatDev              `json:"dev"`
	You           ChatYou              `json:"you"`
	Roles         []ChatRole           `json:"roles"`
	Roots         []ChatRoot           `json:"roots"`
	Actors        []ChatActor          `json:"actors"`
	Participants  []SessionParticipant `json:"participants"`
	Conversations []ChatConversation   `json:"conversations"`
	Streams       []ChatStream         `json:"streams"`
	Next          *ChatNext            `json:"next,omitempty"`
}

// RoutePostToRoot is the route a post to an exposed root takes.
const RoutePostToRoot = "roots.post"

// Chat runs view/chat for the caller, resolved against the session.
func (u SessionViews) Chat(ctx context.Context, c domain.Caller, q ChatViewQuery) (SessionChat, error) {
	if q.Limit < 0 || q.Limit > 1000 {
		return SessionChat{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0..1000"))
	}
	if q.BeforeStep < 0 {
		return SessionChat{}, domain.Invalid("before_step is a session step", domain.FieldDetail("before_step", "range", "1.."))
	}
	if q.Limit == 0 {
		q.Limit = DefaultLedgerViewLimit
	}
	if u.Get == nil || u.ReadLedger == nil {
		return SessionChat{}, domain.New("unavailable.views", "this node serves no session views")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionChat{}, err
	}
	count := r.get.Session.Meter.Get(domain.CounterSteps)
	// the page holding the first step holds the session's opening (its
	// boots, joins and first messages) too, and is the last
	pg, err := u.stepPage(ctx, c, q.BeforeStep, q.Limit)
	if err != nil {
		return SessionChat{}, err
	}
	rows := pg.rows
	r.tail = rows
	out := SessionChat{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: count}, Dev: ChatDev{On: u.Dev},
		You: ChatYou{Subject: c.Identity.Subject, Audience: c.Identity.Audience}, Roles: []ChatRole{}, Roots: []ChatRoot{}, Actors: []ChatActor{},
		Participants: r.participants(), Conversations: []ChatConversation{}, Streams: []ChatStream{}}
	for name, role := range r.get.Roles {
		admits := role.Admits
		if admits == nil {
			admits = []domain.Admit{}
		}
		out.Roles = append(out.Roles, ChatRole{Name: name, Admits: admits, Join: role.Join, Max: role.Max})
	}
	sort.Slice(out.Roles, func(i, j int) bool { return out.Roles[i].Name < out.Roles[j].Name })

	steps := numberSteps(rows, pg.last)
	items := r.chatItems(rows, steps)

	roots := map[string]bool{}
	if r.hasMan {
		for _, x := range r.manif.Session.Exposed {
			root := ChatRoot{Name: x.Root, Agent: r.get.Roots[x.Root], Kind: domain.DefinitionAgent, Refuses: []string{}, Post: RoutePostToRoot}
			if def, ok := r.manif.Agents[x.Root]; ok {
				root.Kind = def.DefinitionKind()
				if def.Relay {
					root.Kind = "relay"
				}
			}
			if _, ok := r.get.Instances[x.Root]; ok || root.Agent == "" {
				root.Instanced = true
			}
			if a, ok := r.byID[root.Agent]; ok {
				if in := domain.InboxOf(a); in != nil {
					root.Refuses = append(root.Refuses, in.Refuse...)
				}
				roots[a.ID] = true
				out.Conversations = append(out.Conversations, ChatConversation{Root: x.Root, Agent: a.ID, Items: conversationOf(items, a.ID)})
			}
			out.Roots = append(out.Roots, root)
		}
	}
	for _, a := range r.actors(false) {
		out.Actors = append(out.Actors, ChatActor{ID: a.ID, Name: a.Name, Kind: a.Kind, Instanced: a.Instanced, Root: a.ParentID == "", ParentID: a.ParentID})
		st := ChatStream{Actor: a.ID, Inbox: []ChatItem{}, Outbox: []ChatItem{}}
		for _, it := range items {
			switch {
			case it.ToAgent == a.ID && (it.What == "said" || it.What == "message" || it.What == "refused"):
				st.Inbox = append(st.Inbox, it)
			case it.FromAgent == a.ID && (it.What == "reply" || it.What == "message" || it.What == "call" || it.What == "held" || it.What == "failed"):
				st.Outbox = append(st.Outbox, it)
			}
		}
		out.Streams = append(out.Streams, st)
	}
	out.Next = pg.next()
	return out, nil
}

// conversationOf is a root's conversation: what the outside said to it,
// what it said to the outside, its held calls and failures, and who
// joined and left.
func conversationOf(items []ChatItem, root string) []ChatItem {
	out := []ChatItem{}
	for _, it := range items {
		switch {
		case it.What == "joined" || it.What == "left":
			out = append(out, it)
		case it.ToAgent == root && it.FromAgent == "" && (it.What == "said" || it.What == "refused"):
			out = append(out, it)
		case it.FromAgent == root && (it.What == "reply" || it.What == "held" || it.What == "failed") && it.ToAgent == "":
			out = append(out, it)
		}
	}
	return out
}

// textOf is a payload's text when it has one.
func textOf(payload json.RawMessage) string {
	var p struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.Text
}

// chatItems is the window's rows as items, oldest first: the messages
// (said by the outside, sent by an actor, refused at the door), the
// outbox entries (a reply, or another entry), the calls each step
// recorded, the held calls, the failures, the joins and leaves.
func (r sessionRead) chatItems(rows []domain.LedgerEntry, steps map[int64]int64) []ChatItem {
	consumedBy := map[int64]int64{} // a message's seq -> the session step that consumed it
	var pending []int64
	for _, e := range rows {
		switch {
		case e.Entry == "processed":
			pending = append(pending, e.Seq)
		case e.Entry == domain.EntryStep:
			for _, seq := range pending {
				consumedBy[seq] = steps[e.Pos]
			}
			pending = nil
		}
	}
	out := []ChatItem{}
	var cur int64 // the session step of the write's step so far
	id := func(e domain.LedgerEntry) string { return "p" + strconv.FormatInt(e.Pos, 10) }
	for _, e := range rows {
		it := ChatItem{ID: id(e), Pos: e.Pos, At: e.At, Kind: e.Kind, FromAgent: e.FromAgent, ToAgent: e.ToAgent, Speaker: e.Speaker}
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			cur = steps[e.Pos]
			var items []domain.Item
			_ = json.Unmarshal(e.Step.Entries, &items)
			for _, x := range items {
				if x.Type == domain.ItemFunctionCall {
					out = append(out, ChatItem{ID: id(e) + ":" + x.CallID, Pos: e.Pos, At: e.At, What: "call", Kind: string(x.Type), SessionStep: cur,
						FromAgent: e.Step.AgentID, Tool: x.Name, Payload: json.RawMessage(nonEmpty(x.Arguments))})
				}
			}
		case e.Entry == "message":
			it.What, it.Text, it.Payload, it.SessionStep, it.DeliverAt = "message", textOf(e.Payload), e.Payload, consumedBy[e.Seq], e.DeliverAt
			switch {
			case e.Kind == string(domain.KindInboxRefused):
				it.What = "refused"
			case e.FromAgent == "" && e.Speaker != nil:
				it.What = "said"
			}
			out = append(out, it)
		case e.Entry == "outbox":
			it.What, it.Text, it.Payload, it.SessionStep, it.For = "message", textOf(e.Payload), e.Payload, cur, e.For
			switch e.Kind {
			case "reply":
				it.What = "reply"
			case domain.OutboxCallWaiting:
				// a held call's signal: the loop records the hold itself as
				// the step's note, never as a ledger event
				var p struct {
					Tool string `json:"tool"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				it.What, it.Tool = "held", p.Tool
			case "error":
				// a park's signal to the outside, told as the person read
				// it: the plain words, and the code (a limit's, or the
				// park's reason)
				var p struct {
					Code    string `json:"code"`
					Reason  string `json:"reason"`
					Message string `json:"message"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				code := p.Code
				if code == "" {
					code = p.Reason
				}
				it.What, it.Text, it.Detail = "failed", p.Message, &ChatDetail{Code: code, Reason: p.Message}
			}
			out = append(out, it)
		case e.Entry == domain.EntryEvent:
			switch e.Kind {
			case domain.LedgerEventTurnCrashed, domain.LedgerEventModelFailure:
				var p struct {
					Error string `json:"error"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				it.What, it.Payload, it.Detail, it.SessionStep = "failed", e.Payload, &ChatDetail{Code: e.Kind, Reason: p.Error}, cur
			case domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft:
				var p struct {
					Participant string `json:"participant"`
					Role        string `json:"role"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				it.What, it.Payload, it.Speaker = "joined", e.Payload, &domain.Speaker{Participant: p.Participant, Role: p.Role}
				if e.Kind == domain.LedgerEventParticipantLeft {
					it.What = "left"
				}
			default:
				it.What = ""
			}
			if it.What != "" {
				out = append(out, it)
			}
		}
		if e.ForkPoint {
			cur = 0
		}
	}
	return out
}

func nonEmpty(s string) string {
	if s == "" {
		return "null"
	}
	return s
}
