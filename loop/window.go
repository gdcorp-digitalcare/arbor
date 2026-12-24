package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// journalItems decodes journal rows into items, oldest first. Rows are
// arrays of items. Rows that do not decode are skipped: the journal may
// hold entries from another behavior, and a malformed row must not block
// a turn.
func journalItems(steps []domain.TurnStep) []domain.Item {
	var out []domain.Item
	for _, s := range steps {
		if len(bytes.TrimSpace(s.Entries)) == 0 {
			continue
		}
		var raws []json.RawMessage
		if err := json.Unmarshal(s.Entries, &raws); err != nil {
			continue
		}
		for _, raw := range raws {
			for _, it := range decodeItem(raw) {
				out = append(out, it)
			}
		}
	}
	return out
}

// decodeItem reads one journaled entry as an item; an entry that is no
// valid item is none.
func decodeItem(raw json.RawMessage) []domain.Item {
	var it domain.Item
	if err := json.Unmarshal(raw, &it); err != nil || it.Check() != nil {
		return nil
	}
	return []domain.Item{it}
}

// resultText is a journaled tool result as the text a model reads.
func resultText(raw json.RawMessage) string {
	s := bytes.TrimSpace(raw)
	if len(s) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(s, &str) == nil {
		return str
	}
	return string(s)
}

// windowKeep is the window over items as the indexes it keeps, ascending
// (model.md §9). A summary at the head is pinned: always kept, never
// counted. Of the rest it keeps everything up to n + slack items; past that
// it cuts back to n, in steps of slack + 1, so the cut moves only once the
// slack has filled again and the kept prefix is stable in between (slack 0:
// the last n items, sliding by one). It drops every result whose call fell
// outside the window (no API accepts an answer without its question). The
// cut may land inside a run of calls (one response's parallel calls, then
// their results), so an orphan can sit mid-window, not only at its head. An
// unanswered call is kept: at the tail it is a resume (see unanswered).
func windowKeep(items []domain.Item, n, slack int) []int {
	keep := make([]int, 0, len(items))
	head := 0
	if len(items) > 0 && domain.IsCompaction(items[0]) {
		keep, head = append(keep, 0), 1
	}
	from := head + windowCut(len(items)-head, n, max(slack, 0))
	called := map[string]bool{}
	for i := from; i < len(items); i++ {
		switch it := items[i]; it.Kind() {
		case domain.ItemFunctionCall:
			called[it.CallID] = true
		case domain.ItemFunctionCallResult:
			if !called[it.CallID] {
				continue
			}
		}
		keep = append(keep, i)
	}
	return keep
}

// windowCut is how many of l items the window leaves out: none up to
// n + slack, then k·(slack+1) for the least k that brings the rest within
// n + slack (l = n+slack+1 cuts back to n; the cut holds until the slack
// has filled again).
func windowCut(l, n, slack int) int {
	if n <= 0 || l <= n+slack {
		return 0
	}
	step := slack + 1
	k := (l - n - slack + step - 1) / step
	return k * step
}

// cleanCut moves a cut at n forward until nothing from n on is a result
// whose call lies before the cut: a call and its result are never split,
// even when one response's calls all precede their results.
func cleanCut(items []domain.Item, n int) int {
	at := map[string]int{} // call id → index
	for i, it := range items {
		if it.Kind() == domain.ItemFunctionCall {
			at[it.CallID] = i
		}
	}
	for i := n; i < len(items); i++ {
		if items[i].Kind() != domain.ItemFunctionCallResult {
			continue
		}
		if c, ok := at[items[i].CallID]; (ok && c < n) || !ok {
			n = i + 1
		}
	}
	return n
}

// unanswered returns the function calls of the last assistant response that
// have no result after them, in call order.
func unanswered(items []domain.Item) []domain.Item {
	last := -1
	for i, it := range items {
		if it.Kind() == domain.ItemFunctionCall {
			// calls of one response are consecutive; find the first of the last run
			if last < 0 || items[i-1].Kind() != domain.ItemFunctionCall {
				last = i
			}
		}
	}
	if last < 0 {
		return nil
	}
	answered := map[string]bool{}
	for _, it := range items[last:] {
		if it.Kind() == domain.ItemFunctionCallResult {
			answered[it.CallID] = true
		}
	}
	var out []domain.Item
	for _, it := range items[last:] {
		if it.Kind() != domain.ItemFunctionCall {
			break
		}
		if !answered[it.CallID] {
			out = append(out, it)
		}
	}
	return out
}

// userItem renders an inbox message as a user item with its provenance.
// The text carries no prefix; render adds it when the model reads it, so a
// journaled message and a live one read the same way.
func userItem(m domain.Message) domain.Item {
	text := payloadText(m.Payload)
	switch m.Kind {
	case domain.KindBoot:
		var boot struct {
			Task    string `json:"task"`
			From    string `json:"from"`
			FromURN string `json:"from_urn"`
		}
		if json.Unmarshal(m.Payload, &boot) == nil && boot.Task != "" {
			from := boot.FromURN
			if from == "" {
				from = boot.From
			}
			text = "Task from " + from + ": " + boot.Task
		} else if text == "" {
			text = "session started"
		}
	case domain.KindWiretap:
		text = observation(m.Payload)
	case domain.KindUndeliverable:
		text = undeliverableWords(m.Payload)
	case domain.MessageKind(domain.TypeCapReached):
		// the kernel's cap_reached from a child (its spawn binding): in
		// words, never numbers (§10.3)
		text = capReachedWords(m.Payload)
	case domain.KindChildEvent:
		var ev domain.ChildEvent
		if json.Unmarshal(m.Payload, &ev) == nil && ev.Event != "" {
			text = ev.Event
			if ev.ExitReason != "" && ev.ExitReason != ev.Event {
				text += " (" + ev.ExitReason + ")"
			}
			if ev.Error != "" {
				text += ": " + ev.Error
			}
		}
	}
	it := domain.UserText(text)
	kind := string(m.Kind)
	if domain.IsChildHeld(m) {
		// not a report and not an end: the history's reported set never counts it (historyReported)
		kind = "child_held"
	}
	it.Arbor = &domain.ItemMeta{Kind: kind, From: m.FromAgent, Seq: m.Seq, Speaker: postedSpeaker(m)}
	return it
}

// messageArtifacts is a user message's payload.artifacts: the refs of
// the session's artifacts it references (usecase.PostMessage checked them).
func messageArtifacts(m domain.Message) []string {
	var p struct {
		Artifacts []string `json:"artifacts"`
	}
	if json.Unmarshal(m.Payload, &p) != nil {
		return nil
	}
	return p.Artifacts
}

// withArtifactRefs appends to a user message's text one line per artifact
// it references, as the model reads it (model.md §2.2 "A message that
// references artifacts"): [artifact <ref>: <mime>, <size> bytes,
// "<description>"], the description where the artifact has one. The model
// reads the bytes with the artifact tools where the bundle grants them. A
// ref the store does not answer (gone, or the store down) reads
// "unavailable": the turn goes on. The lines are part of the item, so a
// journaled message reads the same on resume without the store.
func (r *run) withArtifactRefs(ctx context.Context, m domain.Message, it domain.Item) domain.Item {
	refs := messageArtifacts(m)
	if len(refs) == 0 {
		return it
	}
	lines := []string{it.Text()}
	for _, ref := range refs {
		var art domain.Artifact
		var err error
		if r.e.cfg.Artifacts == nil {
			err = domain.New("unavailable.artifacts", "no artifact store")
		} else {
			art, err = r.e.cfg.Artifacts.Stat(ctx, r.agent.SessionID, ref)
		}
		lines = append(lines, artifactLine(ref, art, err))
	}
	meta := it.Arbor
	out := domain.UserText(strings.Join(lines, "\n"))
	out.Arbor = meta
	return out
}

// artifactLine is one referenced artifact as the model reads it.
func artifactLine(ref string, art domain.Artifact, err error) string {
	if err != nil {
		return "[artifact " + ref + ": unavailable]"
	}
	line := fmt.Sprintf("[artifact %s: %s, %d bytes", ref, art.Mime, art.Bytes)
	if art.Description != "" {
		line += ", " + strconv.Quote(art.Description)
	}
	return line + "]"
}

// postedSpeaker is the speaker PostMessage stamped on a client-posted
// message (a user message or a client event, model.md §4), or nil.
func postedSpeaker(m domain.Message) *domain.Speaker {
	if m.Kind == domain.KindClientEvent {
		m.Kind = domain.KindUserMsg // the same stamp, read the same way
	}
	return speakerOf(m)
}

// speakerOf is the speaker PostMessage stamped on a user message, or nil
// (another kind, or a poster who is no participant). It is the message's
// field (domain.Message.Speaker), the one place it is kept (defect pass
// P5): the payload carries no copy.
func speakerOf(m domain.Message) *domain.Speaker {
	if m.Kind != domain.KindUserMsg || m.Speaker == nil || m.Speaker.Role == "" {
		return nil
	}
	return domain.CloneSpeaker(m.Speaker)
}

// voices is how an agent that admits more than one participant role
// (domain.AgentDef.Participants) names who said each user message (model.md
// §4 "Participants"). nil for every other agent: its items read as they
// always have, byte for byte.
type voices struct {
	names map[string]string // participant id → display name, when the session has one
}

// operatorVoice names a user message no participant posted (an operator).
const operatorVoice = "operator"

// SpeakerTagDisclaimer is the honesty check for a root that admits more
// than one participant role (model.md §4 "Participants", precedent: the
// no-durable-memory disclaimer, loop/memory.go, found 2026-10-02): every
// user message such a root sees carries a speaker tag ("[role Name] ")
// the platform stamped on, and a live run saw the model echo the form in
// its own reply ("[dm] As you both enter…").
const SpeakerTagDisclaimer = `Speaker tags like "[role Name]" are added by the platform to show who spoke; never write one in your own replies.`

// speakerTagDisclaimer is SpeakerTagDisclaimer for a root voices names
// (more than one participant role), else "": a single-role agent's tail
// is unchanged.
func (r *run) speakerTagDisclaimer() string {
	if r.cfg.voices == nil {
		return ""
	}
	return SpeakerTagDisclaimer
}

// prefix is "[role name] ", "[role] ", or "[operator] " for no speaker.
func (v *voices) prefix(s *domain.Speaker) string {
	if s == nil {
		return "[" + operatorVoice + "] "
	}
	if name := v.names[s.Participant]; name != "" {
		return "[" + s.Role + " " + name + "] "
	}
	return "[" + s.Role + "] "
}

// spoken is a user message's text with its speaker, as the model reads it
// (and as a summary, a carried turn and a recall give it back); any other
// item's text, or every item's under nil voices, is the text alone.
func spoken(it domain.Item, v *voices) string {
	if v == nil || it.Arbor == nil || domain.MessageKind(it.Arbor.Kind) != domain.KindUserMsg {
		return it.Text()
	}
	return v.prefix(it.Arbor.Speaker) + it.Text()
}

// render is the model-facing text of a user item: user messages and boots
// are plain (a user message names its speaker under voices); reports,
// notes, wakes, and client events carry their provenance as a bracketed
// prefix; a wiretap item is already rendered.
func render(it domain.Item, v *voices) string {
	text := it.Text()
	if it.Arbor == nil {
		return text
	}
	from := it.Arbor.From
	if from == "" {
		from = "client"
	}
	switch domain.MessageKind(it.Arbor.Kind) {
	case domain.KindChildReport:
		if ph, ok := reportPlaceholderOf(it); ok {
			return renderReport(from, ph)
		}
		return "[report from " + from + "] " + text
	case domain.KindChildEvent, domain.MessageKind(domain.TypeCapReached):
		return "[event from child " + from + "] " + text
	case domain.KindPeerMsg:
		return "[message from " + from + "] " + text
	case domain.KindNote:
		return "[note from " + from + "] " + text
	case domain.KindUndeliverable:
		return "[undeliverable] " + text
	case domain.KindWake:
		return strings.TrimSpace("[wake] " + text)
	case domain.KindClientEvent:
		if sentence, ok := domain.ParticipantFactSentence(text); ok {
			return sentence
		}
		if v != nil && it.Arbor.Speaker != nil {
			// a multi-role root reads who posted it, as for a user message
			return strings.TrimSpace("[client event] " + v.prefix(it.Arbor.Speaker) + text)
		}
		return strings.TrimSpace("[client event] " + text)
	case domain.KindTerminate:
		return "[terminate]"
	case domain.KindUserMsg:
		return spoken(it, v)
	case domain.ItemKindCompaction:
		return "[earlier conversation, summarized] " + text
	}
	return text
}

// forModel is the conversation as the model reads it: user items rendered
// with their provenance (and their speaker under voices), an earlier call's
// digest dropped, everything else as it is. A summary that carries the
// user's turns verbatim (no store held its span) is followed by them.
func forModel(items []domain.Item, v *voices) []domain.Item {
	out := make([]domain.Item, 0, len(items))
	for _, it := range items {
		var verbatim domain.Item
		carries := false
		if it.Arbor != nil && it.Arbor.Compaction != nil {
			verbatim, carries = verbatimTurns(it.Arbor.Compaction)
		}
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleUser && it.Arbor != nil {
			it = domain.UserText(render(it, v))
		}
		if it.Arbor != nil && (it.Arbor.Digest != nil || it.Arbor.Exchange != "" || it.Arbor.Intercepted != "" || it.Kind() == domain.ItemFunctionCallResult) {
			// the digest of what an earlier call saw, the exchange it was
			// recorded as, the intercept that answered it and a tool
			// result's cost and attempts are the step's record
			// (withDigest, stamp, journalTool), not part of
			// the conversation: a request carries none, so it reads the
			// same however the window was walked, and a fork's replay
			// (whose exchanges are records of their own) reads the same as
			// its origin
			meta := *it.Arbor
			meta.Digest, meta.Exchange, meta.Intercepted = nil, "", ""
			if it.Kind() == domain.ItemFunctionCallResult {
				meta.Cost, meta.Attempts = nil, nil
			}
			it.Arbor = &meta
			if reflect.ValueOf(meta).IsZero() {
				it.Arbor = nil
			}
		}
		out = append(out, it)
		if carries {
			out = append(out, verbatim)
		}
	}
	return out
}

// observation renders a wiretap payload (the runtime's tap payload: source,
// direction, kind, and the original payload).
func observation(raw json.RawMessage) string {
	var p struct {
		Source    string          `json:"source"`
		SourceURN string          `json:"source_urn"`
		Direction string          `json:"direction"`
		Kind      string          `json:"kind"`
		Payload   json.RawMessage `json:"payload"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.Direction == string(domain.TapEvent) {
		// an events tap (§7.8): name the agent by id, so the supervisor can
		// inspect it, and never show a budget number (§10.3)
		text := payloadText(scrubBudget(p.Payload))
		if p.Kind == domain.TypeCapReached {
			text = capReachedWords(p.Payload)
		}
		return strings.TrimSpace(fmt.Sprintf("[event %s: agent %s (%s)] %s", p.Kind, p.Source, templateName(p.SourceURN), text))
	}
	who := p.SourceURN
	if who == "" {
		who = p.Source
	}
	return fmt.Sprintf("[observed %s %s from %s] %s", p.Direction, p.Kind, who, payloadText(p.Payload))
}

// undeliverableWords is a bounce as the model reads it (domain.Undeliverable):
// one plain sentence naming who did not get the message and why, then the
// message as it was sent. A reason the loop does not know is named as it
// is (reasons are an open set).
func undeliverableWords(raw json.RawMessage) string {
	u, err := domain.ParseUndeliverable(raw)
	if err != nil || u.To.ID == "" {
		return "a message you sent was not delivered: " + payloadText(raw)
	}
	who := u.To.ID
	if u.To.Definition != "" {
		who = u.To.Definition + " " + u.To.ID
	}
	why := "it has closed and will not come back, so it will never read it"
	if u.Reason != domain.UndeliverableClosed {
		why = "it did not take it (" + u.Reason + ")"
	}
	sentence := "Your message to " + who + " was not delivered: " + why + "."
	content := payloadText(u.Payload)
	if content == "" {
		return sentence
	}
	return sentence + " The message (" + string(u.Kind) + ") was: " + content
}

// payloadText returns the payload's "text" field, or the compact JSON when
// there is no text field, or "" for an empty payload.
func payloadText(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var p struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(raw, &p); err == nil && p.Text != nil {
		return *p.Text
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	s := buf.String()
	if s == "{}" || s == "null" || s == `""` {
		return ""
	}
	return s
}

// Placeholder stands in for a tool result too large to journal inline
// (model.md §9): kind "tool_result" for a stored result, "recall" for the
// result of bringing one back.
type Placeholder struct {
	Kind    string `json:"kind"`
	Bytes   int    `json:"bytes"`
	Preview string `json:"preview"`
	Ref     string `json:"ref,omitempty"` // the artifact holding the bytes, when a store had them
	Key     string `json:"key,omitempty"` // the working-memory key (tr:<tool>:<call>), when stored
}

// PlaceholderThreshold is the inline limit for a tool result;
// PlaceholderPreview is how much of a large one the placeholder keeps.
const (
	PlaceholderThreshold = 4 * 1024
	PlaceholderPreview   = 256
)

// windowSpeakers is the speaker-tag honesty check (§4 "Participants"): a
// multi-role root only, so a single-role agent's tail is unchanged (a
// window source).
func windowSpeakers(_ context.Context, r *run, w *window) {
	if line := r.speakerTagDisclaimer(); line != "" {
		w.items = append(w.items, domain.SystemText(line))
	}
}
