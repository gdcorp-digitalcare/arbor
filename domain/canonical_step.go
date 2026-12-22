package domain

import (
	"encoding/json"
	"strings"
)

// The canonical reading of a session's steps (model.md §2.12 "Compare"):
// each step's four slots (the messages it consumed, the calls it recorded
// and their results, what its write sent, the state's hash) in canonical
// form (Canonical: keys sorted, ids numbered by first appearance across the
// side, times replaced), plus its meter and what an intercept answered.
// One reading serves the compare (usecase.CompareSessions renders its slot
// lines from it) and an eval's checks (module/quality/check reads the parts),
// so a check and a compare agree on what a step did.

// The kinds of a step's recorded items in its canonical reading
// (RecordedItem.Kind).
const (
	RecordedCall   = "call"   // a function call, Name and its arguments
	RecordedResult = "result" // a function call's result, Name and its output's text
	RecordedReply  = "reply"  // an assistant message, its text
	RecordedRaw    = "raw"    // entries that are no items, rendered whole
	// RecordedServerTool is a provider's own tool's use or result (a web
	// search, a fetch): its Body the plain sentence ServerToolSentences
	// gives, never the provider's block.
	RecordedServerTool = "server_tool"
)

// CanonicalDrop and CanonicalIDKeys are the canonical reading's keys left
// out and keys whose value is an id: as a replay's (loop/replay.go), and
// the payloads' own times and addressing.
func CanonicalDrop() []string {
	return []string{"stream", "truncated", "dropped_items", "id", "arbor", "providerData", "wire_name", "at", "created_at", "trace"}
}

// CanonicalIDKeys: see CanonicalDrop.
func CanonicalIDKeys() []string {
	return []string{"callId", "call_id", "agent_id", "child", "from", "to", "participant", "posted_by"}
}

// CanonicalStep is one step read canonically.
type CanonicalStep struct {
	AgentID   string
	Epoch     int64
	Step      int
	Pos       int64
	OriginPos int64
	// Final says the step ended its turn (TurnStep.Final): beside the
	// slots, never one (a recovery check reads it).
	Final    bool
	Consumed []ConsumedMessage
	Recorded []RecordedItem
	Sent     []SentEntry
	// State is the hash of the state the step left (StateHashOf; "" when
	// the step left it unchanged).
	State string
	// Summary is a line for a person: the reply's text, else the calls'
	// names.
	Summary string
	Meter   Meter
	// Intercepted is what answered the step's calls in the real ones'
	// place, "<cutpoint or model> <mode>" each: beside the slots, never one.
	Intercepted []string
}

// ConsumedMessage is a message a step consumed: its kind, its sender (an
// actor's id, "" for a client) and its payload, canonical as a rendering
// and as a value. Missing says the ledger read holds no arrival for it.
type ConsumedMessage struct {
	Kind    string
	From    string
	Payload string
	Value   any
	Missing bool
}

// RecordedItem is one of a step's recorded calls, results or replies:
// Body its canonical rendering (a call's arguments, a result's or a
// reply's text), Value the same as a decoded value (a call's arguments
// as an object), Text a reply's or a result's text with its ids and
// times replaced.
type RecordedItem struct {
	Kind  string
	Name  string
	Body  string
	Value any
	Text  string
}

// SentEntry is a row a step's write added: a message to an actor (To its
// id), an outbox entry (For its audience, when the read holds the
// outside's rows) or a fact; its payload canonical as a rendering and as a
// value. NoStream says no root's stream carries the outbox entry (the
// read holds no OutsideEmitted row for it: a fact published to no one,
// ForNone, or a read without the outside's rows), so it is no audience's,
// though its For reads as the zero ForAll.
type SentEntry struct {
	Entry    string
	Kind     string
	To       string
	For      EntryFor
	NoStream bool
	Payload  string
	Value    any
}

// ConsumedLines are the step's consumed slot as compare renders it.
func (s CanonicalStep) ConsumedLines() []string {
	out := []string{}
	for _, m := range s.Consumed {
		if m.Missing {
			out = append(out, "?")
			continue
		}
		out = append(out, m.Kind+" "+m.Payload)
	}
	return out
}

// RecordedLines are the step's calls slot as compare renders it.
func (s CanonicalStep) RecordedLines() []string {
	out := []string{}
	for _, r := range s.Recorded {
		if r.Kind == RecordedRaw {
			out = append(out, r.Body)
			continue
		}
		if r.Kind == RecordedReply || r.Kind == RecordedServerTool {
			out = append(out, r.Kind+" "+r.Body)
			continue
		}
		out = append(out, r.Kind+" "+r.Name+" "+r.Body)
	}
	return out
}

// SentLines are the step's sent slot as compare renders it.
func (s CanonicalStep) SentLines() []string {
	out := []string{}
	for _, x := range s.Sent {
		out = append(out, x.Entry+" "+x.Kind+" "+x.Payload)
	}
	return out
}

// PastPoint keeps a ledger row past a point: by its own position, or, on a
// fork read against its origin (fork), a copy whose origin position is past
// from or a row the fork made itself.
func PastPoint(from int64, fork bool) func(LedgerEntry) bool {
	return func(e LedgerEntry) bool {
		if !fork {
			return e.Pos > from
		}
		return e.OriginPos == 0 || e.OriginPos > from
	}
}

// canonicalSkip is a fork's and an import's own bookkeeping, never sent.
func canonicalSkip(kind string) bool {
	switch kind {
	case LedgerEventForkReplayed, LedgerEventReplayBranched, LedgerEventForked, LedgerEventFork, LedgerEventImported:
		return true
	}
	return false
}

// CanonicalSteps reads a session's steps that keep keeps, in position
// order, rendered by one Canonical (ids numbered across the side, in the
// order compare has always numbered them). The snapshot must hold the
// ledger (SnapshotQuery.Ledger); an outbox entry's audience is read from
// its Outside rows when it holds them.
func CanonicalSteps(snap SessionSnapshot, keep func(LedgerEntry) bool) []CanonicalStep {
	messages := map[int64]LedgerEntry{}
	for _, e := range snap.Entries {
		if e.Entry == "message" {
			messages[e.Seq] = e
		}
	}
	audience := map[int64]EntryFor{}
	for _, o := range snap.Outside {
		if o.Entry == OutsideEmitted {
			audience[o.Pos] = o.For
		}
	}
	c := NewCanonical(CanonicalDrop(), CanonicalIDKeys())
	var steps []CanonicalStep
	for i, e := range snap.Entries {
		if e.Entry != EntryStep || e.Step == nil || !keep(e) {
			continue
		}
		st := e.Step
		cs := CanonicalStep{AgentID: st.AgentID, Epoch: st.Epoch, Step: st.Step, Pos: e.Pos, OriginPos: e.OriginPos, Final: st.Final,
			Consumed: []ConsumedMessage{}, Recorded: []RecordedItem{}, Sent: []SentEntry{}, State: StateHashOf(st.Notes), Meter: st.Meter}
		for _, seq := range st.Processed {
			m, ok := messages[seq]
			if !ok {
				cs.Consumed = append(cs.Consumed, ConsumedMessage{Missing: true})
				continue
			}
			p, v := c.both(m.Payload)
			cs.Consumed = append(cs.Consumed, ConsumedMessage{Kind: m.Kind, From: m.FromAgent, Payload: p, Value: v})
		}
		cs.Recorded, cs.Summary = recordedOf(c, st.Entries)
		cs.Intercepted = InterceptedOf(*st)
		// what the step sent: the rows its write added after it
		for _, x := range snap.Entries[i+1:] {
			if x.Entry == EntryStep || x.Entry == "processed" {
				break
			}
			if x.FromAgent == st.AgentID && !canonicalSkip(x.Kind) {
				p, v := c.both(x.Payload)
				se := SentEntry{Entry: x.Entry, Kind: x.Kind, To: x.ToAgent, Payload: p, Value: v}
				if x.Entry == "outbox" {
					var emitted bool
					se.For, emitted = audience[x.Pos]
					se.NoStream = !emitted
				}
				cs.Sent = append(cs.Sent, se)
			}
			if x.ForkPoint {
				break
			}
		}
		steps = append(steps, cs)
	}
	return steps
}

// both is raw's canonical rendering and value.
func (c *Canonical) both(raw json.RawMessage) (string, any) {
	r := c.JSON(raw)
	return r, c.JSONForm(raw)
}

// recordedOf is a step's recorded calls and their results, canonical (a
// model's reply, a call with its arguments, a result), and a line for a
// person: the reply's text, else the calls' names.
func recordedOf(c *Canonical, entries json.RawMessage) ([]RecordedItem, string) {
	out := []RecordedItem{}
	var items []Item
	if json.Unmarshal(entries, &items) != nil {
		if len(entries) > 0 {
			p, v := c.both(entries)
			out = append(out, RecordedItem{Kind: RecordedRaw, Body: p, Value: v})
		}
		return out, ""
	}
	var reply string
	var names []string
	sentences := ServerToolSentences(items)
	for i, it := range items {
		if s, ok := sentences[i]; ok {
			out = append(out, RecordedItem{Kind: RecordedServerTool, Body: s, Value: s, Text: s})
			continue
		}
		switch it.Kind() {
		case ItemFunctionCall:
			p, v := c.both(json.RawMessage(it.Arguments))
			out = append(out, RecordedItem{Kind: RecordedCall, Name: it.Name, Body: p, Value: v})
			names = append(names, it.Name)
		case ItemFunctionCallResult:
			text := it.OutputText()
			out = append(out, RecordedItem{Kind: RecordedResult, Name: it.Name, Body: c.Render(text), Value: c.Form(text), Text: c.String(text)})
		case ItemMessage:
			if it.Role == RoleAssistant {
				text := it.Text()
				out = append(out, RecordedItem{Kind: RecordedReply, Body: c.Render(text), Value: c.Form(text), Text: c.String(text)})
				if reply == "" {
					reply = text
				}
			}
		}
	}
	if reply == "" && len(names) > 0 {
		reply = "calls " + strings.Join(names, ", ")
	}
	return out, reply
}

// InterceptedOf is what answered a step's calls in the real ones' place:
// each tool result's and model response's mark (ItemMeta.Intercepted), then
// each intercepted note (the script host's module and http calls) whose
// mode is not live.
func InterceptedOf(st TurnStep) []string {
	var out []string
	var items []Item
	if json.Unmarshal(st.Entries, &items) == nil {
		for _, it := range items {
			if it.Arbor == nil || it.Arbor.Intercepted == "" {
				continue
			}
			if it.Kind() == ItemFunctionCallResult {
				out = append(out, CutTool+":"+it.Name+" "+it.Arbor.Intercepted)
			} else {
				out = append(out, CutModel+" "+it.Arbor.Intercepted)
			}
		}
	}
	for _, n := range NotesOf(st, LoopNoteType(LedgerEventIntercepted)) {
		var p InterceptedPayload
		if json.Unmarshal(n.Body, &p) == nil && p.Mode != InterceptLive {
			out = append(out, p.Cutpoint+" "+p.Mode)
		}
	}
	return out
}
