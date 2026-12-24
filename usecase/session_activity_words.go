package usecase

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The words of view/activity: every sentence an act says, written once,
// here, read top to bottom. The assembly (session_activity.go) gathers an
// act's typed fields and its lesser facts (extras); writeAct makes its lead
// clause from the fields and a rest clause of each extra. The verbs are the
// console's (docs/2026-11-10-design-activity.md §7): Read (heard), Asked the model
// (said), Ran (called), Waiting on and Asked (asked), Sent, Started,
// Replied, Updated its state, Remembered, Bound, Failed, Parked, Refused.
// The page draws the parts; the terminal prints them plainly
// (`arbor session activity`), so the two never disagree.

// The parts of a clause.
func text(v string) Part  { return Part{K: "text", V: v} }
func tool(v string) Part  { return Part{K: "tool", V: v} }
func quote(v string) Part { return Part{K: "quote", V: v} }
func code(v string) Part  { return Part{K: "code", V: v} }

// actNames names an actor and a person by their ids.
type actNames struct {
	actor  func(id string) string
	person func(id string) string
	byName func(name string) string // an actor's id by its name or id ("" none)
}

func (n actNames) actorPart(id string) Part { return Part{K: "actor", V: n.actor(id), ID: id} }

// personPart is a participant as a part (V3): their name, else their role
// ("a user"), the participant's id beside.
func (n actNames) personPart(id string) Part { return Part{K: "person", V: n.person(id), ID: id} }

// childPart is a child named in a join (V4): an actor part when the name
// or id is one of the session's actors, else the name as it was written.
func (n actNames) childPart(name string) Part {
	if n.byName != nil {
		if id := n.byName(name); id != "" {
			return n.actorPart(id)
		}
	}
	return text(name)
}

// writeAct writes a's lead and rest. It reads the walk's facts of the act
// and changes none of them (an act told by a lesser fact alone takes the
// first as its lead from a copy of the list), so an activity settled again
// at a later head is told the same.
func writeAct(a *Act, ab *activityB, n actNames) {
	extras := a.extras
	a.Lead = leadFrom(a, ab, n, &extras)
	if a.Mechanical {
		a.Lead.Mechanical = true
	}
	a.Rest = append(a.Rest, restOf(a, n)...)
	for _, x := range extras {
		if c, ok := x.clause(n); ok {
			a.Rest = append(a.Rest, c)
		}
	}
}

// leadOf is the clause that leads an act: what mattered most.
func leadOf(a *Act, ab *activityB, n actNames) Clause {
	extras := a.extras
	return leadFrom(a, ab, n, &extras)
}

// leadFrom is leadOf with the act's lesser facts in extras: an act told by
// one of them alone takes the first, and extras is the rest.
func leadFrom(a *Act, ab *activityB, n actNames, extras *[]actExtra) Clause {
	switch a.Kind {
	case ActHeard:
		return heardWords(a, ab, n)
	case ActBounced:
		return Clause{Act: a.Kind, Verb: "Got back", Parts: append([]Part{text("its "), code(a.Type), text(" to "), n.actorPart(a.To), text(": ")}, quoted(a.Error)...), Tone: "warn"}
	case ActSaid:
		parts := []Part{}
		if a.replied && len(a.Calls) == 0 {
			return Clause{Act: a.Kind, Verb: "Asked the model", Parts: []Part{text("→ replied")}}
		}
		if a.Text != "" {
			parts = append(parts, text("→ "), quote(a.Text))
		}
		if len(a.Calls) > 0 {
			if a.Text != "" {
				parts = append(parts, text(", then called "))
			} else {
				parts = append(parts, text("→ called "))
			}
			for i, c := range a.Calls {
				if i > 0 {
					parts = append(parts, text(", "))
				}
				parts = append(parts, tool(c))
			}
		}
		if len(parts) == 0 {
			parts = append(parts, text("→ nothing"))
		}
		return Clause{Act: a.Kind, Verb: "Asked the model", Parts: parts}
	case ActCalled:
		if c, ok := frameworkWords(a, n); ok {
			return c
		}
		parts := callParts(a.Tool, a.ArgsPreview)
		if a.ResultPreview == "" && a.Error == "" && a.DurationMS == nil {
			return Clause{Act: a.Kind, Verb: "Running", Parts: parts}
		}
		return withResult(Clause{Act: a.Kind, Verb: "Ran", Parts: parts}, a)
	case ActAsked:
		return askedWords(a, n)
	case ActAskedPerson:
		return askedPersonWords(a, n)
	case ActStarted:
		if w := a.Workspace; w != nil {
			parts := []Part{text("the workspace "), n.actorPart(a.To), text(" on "), code(w.Repo)}
			if w.Branch != "" {
				parts = append(parts, text(" at "), code(w.Branch))
			}
			return Clause{Act: a.Kind, Verb: "Opened", Parts: parts}
		}
		parts := []Part{n.actorPart(a.To)}
		if a.Type != "" {
			parts = append(parts, text(" ("), code(a.Type), text(")"))
		}
		if a.Preview != "" {
			parts = append(parts, text(" with the task "), quote(a.Preview))
		}
		return Clause{Act: a.Kind, Verb: "Started", Parts: parts}
	case ActWaited:
		parts := []Part{}
		for i, c := range a.Children {
			if i > 0 {
				parts = append(parts, text(", "))
			}
			parts = append(parts, n.childPart(c))
		}
		if len(parts) == 0 {
			parts = append(parts, text("what it started"))
		}
		parts = append(parts, text(" to report back"))
		return Clause{Act: a.Kind, Verb: "Waited for", Parts: parts}
	case ActSent:
		if a.Copy != nil {
			return copyClause(a.Kind, a.Copy, a.To, a.Preview, n)
		}
		if a.Type == string(domain.KindTerminate) {
			return Clause{Act: a.Kind, Verb: "Closed", Parts: []Part{n.actorPart(a.To)}}
		}
		parts := []Part{code(a.Type), text(" to ")}
		if a.To == "" {
			parts = append(parts, text("the outside"))
		} else {
			parts = append(parts, n.actorPart(a.To))
		}
		if a.Preview != "" {
			parts = append(parts, text(": "), quote(a.Preview))
		}
		return Clause{Act: a.Kind, Verb: "Sent", Parts: parts}
	case ActReplied:
		if a.To != "" {
			return Clause{Act: a.Kind, Verb: "Reported back to", Parts: append([]Part{n.actorPart(a.To), text(": ")}, quoted(a.Preview)...)}
		}
		return Clause{Act: a.Kind, Verb: "Replied", Parts: quoted(a.Preview)}
	case ActNoted:
		if a.From != "" {
			// an inline child's turn of its own, seen by its parent
			parts := []Part{n.actorPart(a.From)}
			if a.Text != "" {
				parts = append(parts, text(": "), quote(previewText(a.Text)))
			} else {
				parts = append(parts, text(" take a turn of its own"))
			}
			return Clause{Act: a.Kind, Verb: "Saw", Parts: parts}
		}
		return Clause{Act: a.Kind, Verb: "Noted", Parts: quoted(previewText(a.Text))}
	case ActChanged:
		return Clause{Act: a.Kind, Verb: "Updated its state", Parts: []Part{}}
	case ActCrashed:
		parts := []Part{}
		if a.Failure != nil && a.Failure.Attempt > 0 {
			parts = append(parts, text("on attempt "+strconv.Itoa(a.Failure.Attempt)))
		}
		return Clause{Act: a.Kind, Verb: "Failed", Parts: append(parts, failureParts(a.Failure)...), Tone: "bad"}
	case ActParked:
		return Clause{Act: a.Kind, Verb: "Parked", Parts: failureParts(a.Failure), Tone: "bad"}
	case ActRefused:
		if a.Type == "inbox" {
			// a message the door turned away (part b): who, never the text
			parts := []Part{text("a message from " + Article(a.Role) + " "), code(a.Role)}
			if a.From != "" {
				parts = []Part{text("a message from "), n.personPart(a.From)}
			}
			parts = append(parts, text(" at the door"))
			return Clause{Act: a.Kind, Verb: "Refused", Parts: append(parts, quotedAfter(a.Reason)...), Tone: "warn"}
		}
		return Clause{Act: a.Kind, Verb: "Was refused", Parts: []Part{code(a.Type)}, Tone: "warn"}
	case ActClosed:
		return closedClause(a.Pending)
	case ActJudged:
		parts := append([]Part{code(a.Eval), text(" v" + strconv.Itoa(a.Version))}, windowParts(a.Window)...)
		tone := ""
		if a.Score != nil {
			parts = append(parts, text(": "), code(score(*a.Score)))
		} else {
			parts = append(parts, text(": no score"))
		}
		if a.Threshold != nil {
			parts = append(parts, text(" against "), code(score(*a.Threshold)))
		}
		if a.Passed != nil {
			if *a.Passed {
				parts = append(parts, text(", passed"))
			} else {
				parts, tone = append(parts, text(", failed")), "bad"
			}
		}
		return Clause{Act: a.Kind, Verb: "Judged by", Parts: parts, Tone: tone}
	}
	// a step told by one of its lesser facts alone
	if len(*extras) > 0 {
		x := (*extras)[0]
		*extras = (*extras)[1:]
		if c, ok := x.clause(n); ok {
			c.Act = a.Kind
			return c
		}
	}
	return Clause{Act: a.Kind, Verb: a.Kind, Parts: []Part{}}
}

// windowParts is what a grade judged, after its eval (V16): " over the
// whole session", " over its first turn (steps 1 to 2)", " over its turns
// 3 to 5 (steps 9 to 14)"; nothing when the window holds none of its steps.
func windowParts(w *ActWindow) []Part {
	if w == nil {
		return nil
	}
	if w.Whole {
		return []Part{text(" over the whole session" + stepsText(w.FromStep, w.ToStep))}
	}
	if len(w.Turns) == 0 {
		return nil
	}
	var turns string
	switch {
	case len(w.Turns) == 1 && w.Turns[0] == 1:
		turns = "its first turn"
	case len(w.Turns) == 1:
		turns = "its turn " + strconv.FormatInt(w.Turns[0], 10)
	default:
		turns = "its turns " + strconv.FormatInt(w.Turns[0], 10) + " to " + strconv.FormatInt(w.Turns[len(w.Turns)-1], 10)
	}
	return []Part{text(" over " + turns + stepsText(w.FromStep, w.ToStep))}
}

// stepsText is a window's session steps in words: " (step 4)", " (steps 1
// to 2)"; "" for none.
func stepsText(from, to int64) string {
	switch {
	case from == 0:
		return ""
	case from == to:
		return " (step " + strconv.FormatInt(from, 10) + ")"
	}
	return " (steps " + strconv.FormatInt(from, 10) + " to " + strconv.FormatInt(to, 10) + ")"
}

// The framework's message kinds as a heard act tells them (part (a) of
// the second survey): in words of their own, never their JSON (kindWords),
// or as their content, which is an app's or a person's (kindContent); a
// delivery of a listener's binding is never stored (kindNeverRead). Every
// kind domain declares has an entry; a test fails on one without.
const (
	kindWords     = "words"
	kindContent   = "content"
	kindNeverRead = "never read"
)

var heardKinds = map[string]string{
	string(domain.KindBoot):                 kindContent, // its task
	string(domain.KindUserMsg):              kindContent,
	string(domain.KindChildReport):          kindContent, // the child's report
	string(domain.KindPeerMsg):              kindContent,
	string(domain.KindNote):                 kindContent,
	string(domain.KindClientEvent):          kindContent, // a client's own event (a held call's answer is told by its call)
	string(domain.KindUndeliverable):        kindContent, // the bounced message's own
	string(domain.KindChildEvent):           kindWords,
	string(domain.KindWake):                 kindWords,
	string(domain.KindTerminate):            kindWords,
	string(domain.KindUnpark):               kindWords,
	string(domain.KindInbox):                kindWords,
	string(domain.KindInboxRefused):         kindWords,
	domain.TypeHeard:                        kindWords,
	domain.LedgerEventParticipantJoined:     kindWords,
	domain.LedgerEventParticipantLeft:       kindWords,
	domain.LedgerEventParticipantIdentified: kindWords,
	string(domain.KindWiretap):              kindNeverRead,
}

// heardWords is a message it read: from a person, an actor, the outside,
// its own timer; a boot is how it was started.
func heardWords(a *Act, ab *activityB, n actNames) Clause {
	from := func() Part {
		switch {
		case a.From != "" && n.actor(a.From) != a.From:
			return n.actorPart(a.From)
		case a.From != "":
			return n.personPart(a.From)
		}
		return text("the outside")
	}
	var x actExtra
	for _, e := range a.extras {
		if e.kind == extraHeard {
			x = e
		}
	}
	c := Clause{Act: a.Kind, Verb: "Read"}
	switch a.Type {
	case domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft, domain.LedgerEventParticipantIdentified:
		who := Part{K: "person", V: x.key, ID: x.to}
		if x.key == "" {
			who = n.personPart(x.to)
		}
		verb := map[string]string{domain.LedgerEventParticipantJoined: " joined", domain.LedgerEventParticipantLeft: " left",
			domain.LedgerEventParticipantIdentified: " was identified"}[a.Type]
		c.Verb, c.Parts = "Heard", []Part{who, text(verb)}
		if x.typ != "" && a.Type == domain.LedgerEventParticipantJoined {
			c.Parts = append(c.Parts, text(" as "), code(x.typ))
		}
		return c
	}
	if x.schedule {
		c.Parts = []Part{text("a schedule's "), code(a.Type)}
		if x.key != "" {
			c.Parts = []Part{text("the schedule "), code(x.key), text("'s "), code(a.Type)}
		}
		if a.Preview != "" {
			c.Parts = append(c.Parts, text(": "), quote(a.Preview))
		}
		return c
	}
	if cp := a.Copy; cp != nil {
		// a copy of another message (V17): whose copy, of what, from whom
		c.Parts = append(append([]Part{from(), text("'s copy of ")}, copiedParts(cp, n)...), quotedAfter(a.Preview)...)
		return c
	}
	self := x.self
	switch domain.MessageKind(a.Type) {
	case domain.KindInbox:
		// "An operator set front to refuse the role `customer`: “handed to a person”"
		in := a.Inbox
		if in == nil {
			in = &ActInbox{}
		}
		c.Verb, c.Parts = "An operator set", inboxParts(in, n.actorPart(ab.a.Actor))
		return c
	case domain.KindInboxRefused:
		c.Verb, c.Parts = "Counted", []Part{text("a message the door refused")}
		if a.Role != "" {
			c.Parts = append(c.Parts, roleParts(" from ", []string{a.Role})...)
		}
		return c
	case domain.KindBoot:
		if a.From == "" {
			c.Verb, c.Parts = "Started", []Part{text("with the session")}
			return c
		}
		c.Verb, c.Parts = "Started by", []Part{from()}
		if a.Preview != "" {
			c.Parts = append(c.Parts, text(" with the task "), quote(a.Preview))
		}
		return c
	case domain.KindChildReport:
		c.Parts = append([]Part{from(), text("'s report: ")}, quoted(a.Preview)...)
		return c
	case domain.KindChildEvent:
		if a.Event == "" {
			c.Parts = append([]Part{from(), text("'s event: ")}, quoted(a.Preview)...)
			return c
		}
		c.Verb, c.Parts = "Heard", append([]Part{from(), text(" ")}, eventParts(a.Event, a.SpentMicros, a.Error, a.Preview)...)
		if a.Event != domain.ChildEventClosed && a.Event != domain.ChildEventHeld {
			c.Tone = "warn"
		}
		return c
	case domain.KindTerminate:
		c.Verb, c.Parts = "Was asked to stop", []Part{}
		if x.own {
			c.Verb = "Closed itself"
		}
		if a.From != "" && !self {
			c.Parts = append(c.Parts, text("by "), from())
		}
		switch {
		case a.EndCause != nil && a.EndCause.Kind == EndCauseParentClosed:
			c.Verb, c.Parts = "Ended with its parent", []Part{n.actorPart(a.EndCause.Parent)}
		case a.EndCause != nil && a.EndCause.Kind == EndCauseTerminated:
			c.Verb, c.Parts = "Was terminated by an operator", []Part{}
		case a.EndReason == domain.EndReasonIdle:
			// the node's sweeper stopped it (V8)
			c.Verb, c.Parts = "Was stopped", []Part{text(": idle")}
			if a.Limit != "" {
				c.Parts = append(c.Parts, text(" for "), code(a.Limit))
			}
		case a.EndReason == domain.EndReasonMaxLifetime:
			c.Verb, c.Parts = "Was stopped", []Part{text(": it reached its lifetime")}
			if a.Limit != "" {
				c.Parts = append(c.Parts, text(" of "), code(a.Limit))
			}
		default:
			if w := endReasonWords(a.EndReason); w != "" {
				c.Parts = append(c.Parts, text(": "+w))
			}
		}
		return c
	case domain.KindUnpark:
		c.Verb, c.Parts = "Was unparked", []Part{}
		return c
	}
	if a.Type == string(domain.KindWake) && a.Event == domain.WakeCheckup {
		c.Verb, c.Parts = "Looked in on", []Part{n.actorPart(a.To)}
		return c
	}
	if a.Type == string(domain.KindWake) && a.Event == domain.WakeRetry {
		c.Verb, c.Parts = "Woke to retry", []Part{text("its turn")}
		return c
	}
	if self || a.Type == string(domain.KindWake) {
		c.Verb, c.Parts = "Woke", []Part{text("at its own timer")}
		if a.Preview != "" && a.Preview != "{}" {
			c.Parts = append(c.Parts, text(": "), quote(a.Preview))
		}
		return c
	}
	if a.Type == string(domain.KindUserMsg) {
		c.Parts = []Part{text("a message from "), from()}
	} else {
		c.Parts = []Part{code(a.Type), text(" from "), from()}
	}
	if a.Preview != "" {
		c.Parts = append(c.Parts, text(": "), quote(a.Preview))
	}
	return c
}

// inboxParts is an inbox control as set, after its subject: "front to
// refuse the role `customer`: “handed to a person”", "front to accept
// everyone again".
func inboxParts(in *ActInbox, who Part) []Part {
	if len(in.Refuse) == 0 {
		return []Part{who, text(" to accept everyone again")}
	}
	parts := append([]Part{who}, roleParts(" to refuse ", in.Refuse)...)
	if in.Reason != "" {
		return append(parts, text(": "), quote(in.Reason))
	}
	return append(parts, quotedAfter(in.Message)...)
}

// roleParts is roles as a sentence names them after the words before
// them, by name and never made plural (an English plural of an open set of
// ids is a guess): " to refuse the role `customer`", " to refuse the roles
// `customer`, `staff`".
func roleParts(before string, roles []string) []Part {
	if len(roles) == 1 {
		return []Part{text(before + "the role "), code(roles[0])}
	}
	parts := []Part{text(before + "the roles ")}
	for i, r := range roles {
		if i > 0 {
			parts = append(parts, text(", "))
		}
		parts = append(parts, code(r))
	}
	return parts
}

// Article is the indefinite article a sentence writes before a variable
// word (a role, a kind): "an" before a vowel sound, else "a". The sound is
// read from the spelling, with the few spellings that sound otherwise
// ("user", "unit", "euro", "one": a; "hour", "honest", "heir": an).
// Every sentence of the view that writes an article before such a word
// asks it, and the terminal's printout too.
func Article(word string) string {
	w := strings.ToLower(word)
	for _, p := range []string{"hour", "honest", "honor", "honour", "heir"} {
		if strings.HasPrefix(w, p) {
			return "an"
		}
	}
	for _, p := range []string{"uni", "use", "usu", "uti", "ure", "uri", "uro", "eu", "one", "once"} {
		if strings.HasPrefix(w, p) {
			return "a"
		}
	}
	if w != "" && strings.ContainsRune("aeiou", rune(w[0])) {
		return "an"
	}
	return "a"
}

// copiedParts is the message a copy copies: "a message from ana", "`text`
// from front", "a message from the outside".
func copiedParts(cp *ActCopy, n actNames) []Part {
	if cp.Kind == CopyOutbox {
		// its own entry: "its `reply`"
		return []Part{text("its "), code(cp.Type)}
	}
	who := text("the outside")
	switch cp.FromKind {
	case "person":
		who = n.personPart(cp.From)
	case "actor":
		who = n.actorPart(cp.From)
	}
	if cp.Type == string(domain.KindUserMsg) {
		return []Part{text("a message from "), who}
	}
	return []Part{code(cp.Type), text(" from "), who}
}

// copyClause is a copy sent (V17): "Copied a message from ana to watcher:
// “hello”".
func copyClause(act string, cp *ActCopy, to, preview string, n actNames) Clause {
	parts := append(copiedParts(cp, n), text(" to "), n.actorPart(to))
	return Clause{Act: act, Verb: "Copied", Parts: append(parts, quotedAfter(preview)...)}
}

// quotedAfter is ": “text”", or nothing for no text.
func quotedAfter(s string) []Part {
	if s == "" {
		return nil
	}
	return []Part{text(": "), quote(s)}
}

// eventParts is a child's lifecycle event as it reads after its name:
// "closed, having spent $0.0002", "parked: “the reason”".
func eventParts(event string, spent int64, reason, tool string) []Part {
	var parts []Part
	switch event {
	case domain.ChildEventClosed:
		parts = []Part{text("closed")}
	case domain.ChildEventParked:
		parts = []Part{text("parked")}
	case domain.ChildEventCrashed:
		parts = []Part{text("crashed with no retries left")}
	case domain.ChildEventStalled:
		parts = []Part{text("stalled and was stopped")}
	case domain.ChildEventMaxSteps:
		parts = []Part{text("reached its step limit")}
	case domain.ChildEventHeld:
		// not a transition and no report: the child waits on its parent's answer
		parts = []Part{text("asked its parent to approve "), code(tool)}
	default:
		parts = []Part{text("reported "), code(event)}
	}
	if spent > 0 {
		parts = append(parts, text(", having spent "), code(dollars(spent)))
	}
	if reason != "" {
		parts = append(parts, text(": "), quote(reason))
	}
	return parts
}

// endReasonWords is why something ended, in words (domain's end reasons);
// "" for none, an unknown one as it is written.
func endReasonWords(reason string) string {
	switch reason {
	case "":
		return ""
	case domain.EndReasonResolved:
		return "its work was done"
	case domain.EndReasonTransferred:
		return "it was handed on"
	case domain.EndReasonClosedByClient:
		return "the session was closed"
	case domain.EndReasonTerminated:
		return "it was terminated"
	case domain.EndReasonIdle:
		return "it was idle too long"
	case domain.EndReasonMaxLifetime:
		return "it reached the end of its lifetime"
	case domain.EndReasonCrashed:
		return "it crashed"
	case domain.EndReasonReplayBranched:
		return "the replay branched"
	}
	return reason
}

// frameworkWords is a framework tool's call told by what it did (V7): its
// result, the tool's JSON, is a mechanical rest clause (frameworkResult).
func frameworkWords(a *Act, n actNames) (Clause, bool) {
	if _, ok := frameworkTools[a.Tool]; !ok {
		return Clause{}, false
	}
	c := Clause{Act: a.Kind, Parts: []Part{}}
	switch a.Tool {
	case "set_status":
		c.Verb, c.Parts = "Set its status", quoted(a.detail)
	case "remember":
		c.Verb, c.Parts = "Remembered", []Part{code(a.detail)}
	case "forget":
		c.Verb, c.Parts = "Forgot", []Part{code(a.detail)}
	case "recall":
		c.Verb, c.Parts = "Recalled", []Part{code(a.detail)}
		if a.found != nil && !*a.found {
			c.Parts = append(c.Parts, text(": not found"))
			c.Tone = "warn"
		}
	case "send":
		c.Verb, c.Parts = "Sent a message to", []Part{n.childPart(a.detail)}
	case "close":
		c.Verb = "Closed"
		for i, ch := range a.Children {
			if i > 0 {
				c.Parts = append(c.Parts, text(", "))
			}
			c.Parts = append(c.Parts, n.childPart(ch))
		}
	case "end_session":
		c.Verb, c.Parts = "Ended the session", quoted(a.detail)
	}
	if a.Error != "" {
		c.Parts = append(c.Parts, text(" → failed: "), quote(a.Error))
		c.Tone = "bad"
	}
	return c, true
}

// askedWords is a call another actor served (a workspace's operation, its
// kind as the send named it), or one the outside will answer.
func askedWords(a *Act, n actNames) Clause {
	op := []Part{tool(a.Tool)}
	if a.Type != "" {
		op = []Part{tool(a.Type)}
	}
	if d := a.detail; d != "" {
		op = append(op, text(" "), code(d))
	}
	done := a.ResultPreview != "" || a.Error != "" || a.Answer != ""
	if a.To == "" {
		if !done {
			return Clause{Act: a.Kind, Verb: "Waiting on", Parts: append([]Part{text("outside work for ")}, op...), Tone: "warn"}
		}
		return withResult(Clause{Act: a.Kind, Verb: "Asked", Parts: append([]Part{text("outside work for ")}, op...)}, a)
	}
	if !done {
		return Clause{Act: a.Kind, Verb: "Waiting on", Parts: append([]Part{n.actorPart(a.To), text(" for ")}, op...)}
	}
	c := Clause{Act: a.Kind, Verb: "Asked", Parts: append([]Part{n.actorPart(a.To), text(": ")}, op...)}
	if a.exit != "" && a.Error == "" {
		c.Parts = append(c.Parts, text(" → exit "), code(a.exit))
		if a.exit != "0" {
			c.Tone = "warn"
		}
		return c
	}
	return withResult(c, a)
}

// askedPersonWords is a call a person had to approve or answer.
func askedPersonWords(a *Act, n actNames) Clause {
	// an approval is the call's own act (V15): waiting, then answered and,
	// once approved, run; its result after it
	verb := "approve "
	if a.Type != "approval" {
		verb = "answer "
	}
	what := append(append(addresseeParts(a.to, n), text(" to "+verb)), callParts(a.Tool, a.ArgsPreview)...)
	if a.Text != "" {
		what = append(what, text(": "), quote(a.Text))
	}
	if a.Answer == "" {
		return Clause{Act: a.Kind, Verb: "Waiting on", Parts: what, Tone: "warn"}
	}
	return withResult(Clause{Act: a.Kind, Verb: "Asked", Parts: what}, a)
}

// addresseeParts is who a held call waits on, as a sentence names them
// (V18): a participant, "a `staff`" (anyone holding the role), "an
// operator", "a person" (anyone who may post).
func addresseeParts(to *domain.CallAddressee, n actNames) []Part {
	switch {
	case to == nil:
		return []Part{text("a person")}
	case to.Operators:
		return []Part{text("an operator")}
	case to.Parent:
		return []Part{text("its parent")}
	case to.Participant != "":
		return []Part{n.personPart(to.Participant)}
	}
	return []Part{text(Article(to.Role) + " "), code(to.Role)}
}

// needWords is what a need waits for when the app gave no reason (V18).
func needWords(kind, tool string) string {
	switch kind {
	case "approval":
		return tool + " needs a person's approval before it runs"
	case "connection":
		return tool + " waits for a connection to be authorized"
	}
	return tool + " waits for a person's answer"
}

// quietClause is a quiet run in words (V12): "Took 3 turns that changed
// nothing", "Took 1 turn that changed its state alone": the one line that
// stands in for turns of bookkeeping, always shown, so never mechanical.
func quietClause(q QuietRun) Clause {
	what, act := " that changed nothing", ActNoted
	if q.Kind == "state_only" {
		what, act = " that changed its state alone", ActChanged
	}
	return Clause{Act: act, Verb: "Took", Parts: []Part{text(plural(q.Count, "turn") + what)}}
}

// restOf is the clauses an act's own fields add after its lead.
func restOf(a *Act, n actNames) []Clause {
	var out []Clause
	switch a.Kind {
	case ActAskedPerson:
		if a.Answer != "" {
			// "Approved by ops after 3s", "Timed out: nobody answered
			// after 1h00m": each phrase after the one before it
			parts := []Part{}
			switch a.Answer {
			case domain.CallSettledTimedOut:
				parts = append(parts, text(": nobody answered"))
			default:
				if a.AnsweredBy != "" {
					parts = append(parts, text("by "+a.AnsweredBy))
				}
			}
			if a.WaitedMS != nil {
				after := "after " + Elapsed(*a.WaitedMS)
				if len(parts) > 0 {
					after = " " + after
				}
				parts = append(parts, text(after))
			}
			tone := ""
			if a.Answer == domain.CallSettledDenied || a.Answer == domain.CallSettledTimedOut {
				tone = "warn"
			}
			out = append(out, Clause{Act: a.Kind, Verb: settledVerb(a.Answer), Parts: parts, Tone: tone})
		}
	case ActWaited:
		switch a.Ended {
		case "reported":
			parts := []Part{}
			if a.WaitedMS != nil {
				parts = append(parts, text("after "+Elapsed(*a.WaitedMS)))
			}
			out = append(out, Clause{Act: a.Kind, Verb: "All reported", Parts: parts})
		case "timed_out":
			parts := []Part{}
			if a.WaitedMS != nil {
				parts = append(parts, text("after "+Elapsed(*a.WaitedMS)))
			}
			if len(a.Missing) > 0 {
				parts = append(parts, text(": "))
				for i, id := range a.Missing {
					if i > 0 {
						parts = append(parts, text(", "))
					}
					parts = append(parts, n.actorPart(id))
				}
				parts = append(parts, text(" never reported"))
			}
			out = append(out, Clause{Act: a.Kind, Verb: "Gave up", Parts: parts, Tone: "warn"})
		default:
			if a.ResultPreview != "" {
				out = append(out, Clause{Act: a.Kind, Verb: "Was told", Parts: []Part{quote(a.ResultPreview)}})
			}
		}
	case ActCrashed:
		if len(a.Batch) > 0 {
			parts := []Part{}
			for i, c := range a.Batch {
				if i > 0 {
					parts = append(parts, text(", "))
				}
				parts = append(parts, causeParts(c, n)...)
			}
			if a.BatchMore > 0 {
				parts = append(parts, text(" and "+strconv.Itoa(a.BatchMore)+" more"))
			}
			out = append(out, Clause{Act: a.Kind, Verb: "Was handling", Parts: parts})
		}
		if f := a.Failure; f != nil {
			if f.Retrying {
				out = append(out, Clause{Act: a.Kind, Verb: "Retried", Parts: []Part{}, Mechanical: true})
			} else {
				out = append(out, Clause{Act: a.Kind, Verb: "Not retried", Parts: []Part{}, Tone: "bad"})
			}
		}
	}
	if _, ok := frameworkTools[a.Tool]; ok && a.Kind == ActCalled && a.ResultPreview != "" && a.Error == "" {
		// the framework tool's JSON result: behind mechanics (V7)
		out = append(out, Clause{Act: a.Kind, Verb: "Was told", Parts: []Part{quote(a.ResultPreview)}, Mechanical: true})
	}
	if s := a.Served; s != nil && s.Steps > 0 {
		c := Clause{Act: a.Kind, Verb: "Served by", Parts: []Part{n.actorPart(s.Actor), text(" in " + plural(s.Steps, "step"))}, Mechanical: true}
		if s.Failed {
			c.Tone = "bad"
		}
		out = append(out, c)
	}
	return out
}

// causeParts is a message of a batch as it reads: what and from whom, and
// what it said.
func causeParts(c ActivityCause, n actNames) []Part {
	var parts []Part
	switch c.Kind {
	case "start":
		parts = []Part{text("its start with the session")}
	case "timer":
		parts = []Part{text("its own timer")}
	case "schedule":
		if c.Schedule != "" {
			parts = []Part{text("the schedule "), code(c.Schedule), text("'s "), code(c.Type)}
		} else {
			parts = []Part{text("a schedule's "), code(c.Type)}
		}
	case "person":
		if c.Type == string(domain.KindUserMsg) {
			parts = []Part{text("a message from "), n.personPart(c.From)}
		} else {
			parts = []Part{code(c.Type), text(" from "), n.personPart(c.From)}
		}
	case "actor":
		parts = []Part{code(c.Type), text(" from "), n.actorPart(c.From)}
	default:
		parts = []Part{code(c.Type), text(" from the outside")}
	}
	if c.Preview != "" {
		parts = append(parts, text(": "), quote(c.Preview))
	}
	return parts
}

// withResult adds a call's result to its clause: what it returned, or
// that it failed.
func withResult(c Clause, a *Act) Clause {
	switch {
	case a.Error != "":
		c.Parts = append(c.Parts, text(" → failed: "), quote(a.Error))
		c.Tone = "bad"
	case a.ResultPreview != "":
		c.Parts = append(c.Parts, text(" → "), quote(a.ResultPreview))
	}
	return c
}

func settledVerb(answer string) string {
	switch answer {
	case domain.CallSettledApproved:
		return "Approved"
	case domain.CallSettledDenied:
		return "Denied"
	case domain.CallSettledTimedOut:
		return "Timed out"
	}
	return "Answered"
}

// callParts is a call as it reads: tool(args), or the tool alone.
func callParts(name, args string) []Part {
	if args == "" || args == "{}" {
		return []Part{tool(name)}
	}
	return []Part{tool(name), text("("), code(args), text(")")}
}

func quoted(s string) []Part {
	if s == "" {
		return []Part{}
	}
	return []Part{quote(s)}
}

func failureParts(f *ActivityFailure) []Part {
	if f == nil || f.Reason == "" {
		return []Part{}
	}
	return []Part{text(": "), quote(previewText(f.Reason))}
}

func closedClause(pending int) Clause {
	if pending == 0 {
		return Clause{Act: ActClosed, Verb: "Closed", Parts: []Part{}}
	}
	return Clause{Act: ActClosed, Verb: "Closed", Parts: []Part{text("with " + plural(pending, "timer") + " still pending")}, Tone: "warn"}
}

func score(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// Elapsed is a duration in milliseconds as a person reads it: 340ms, 9.8s,
// 5m53s, 2h05m.
func Elapsed(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", ms)
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

// ---- the lesser facts --------------------------------------------------------

// actExtra is a lesser fact of an act's steps: what it sent beside its
// call, posted, a timer it set, a message it withdrew, a memory note, a
// binding, a cap, its close.
type actExtra struct {
	kind       string
	to, typ    string
	preview    string
	via        string
	key        string
	op, scope  string
	at         *time.Time
	count      int
	mechanical bool
	lifecycle  bool // the framework's lifecycle: bookkeeping, unless the activity holds more
	speaker    *LedgerSpeaker
	self       bool
	own        bool // sent by a step of its own (not posted in its name from outside)
	schedule   bool
	copy       *ActCopy // a sent copy of another message (V17)
	inbox      *ActInbox
}

// The extras' kinds.
const (
	extraHeard      = "heard" // a heard act's own facts: no clause
	extraSent       = "sent"
	extraPosted     = "posted"
	extraStatus     = "status"
	extraTimer      = "timer"
	extraWithdrew   = "withdrew"
	extraRemembered = "remembered"
	extraBound      = "bound"
	extraCap        = "cap"
	extraClosed     = "closed"
	extraTold       = "told"    // its own child_event, to its parent: typ the event, count what it spent
	extraOutcome    = "outcome" // the session's outcome, posted at a root's close: typ the status, op the end reason
	extraInbox      = "inbox"   // its inbox control changed (its inbox entry)
)

// actKind is the act a step told by this fact alone is.
func (x actExtra) actKind() string {
	switch x.kind {
	case extraSent, extraPosted, extraTold, extraOutcome:
		return ActSent
	case extraWithdrew, extraTimer, extraStatus:
		return ActWithdrawn
	case extraInbox:
		return ActChanged
	case extraRemembered:
		return ActRemembered
	case extraBound:
		return ActBound
	case extraCap:
		return ActRefused
	case extraClosed:
		return ActClosed
	}
	return x.kind
}

// fill gives an act told by this fact alone its typed fields.
func (x actExtra) fill(a *Act) {
	switch x.kind {
	case extraSent:
		a.To, a.Type, a.Preview, a.Copy = x.to, x.typ, x.preview, x.copy
		a.extras = nil
	case extraPosted:
		a.Type, a.Preview = x.typ, x.preview
		a.extras = nil
	case extraCap:
		a.Type = x.typ
		a.extras = nil
	case extraClosed:
		a.Pending = x.count
		a.extras = nil
	case extraTold:
		a.To, a.Type, a.Event, a.SpentMicros = x.to, string(domain.KindChildEvent), x.typ, int64(x.count)
	case extraStatus:
		a.Mechanical = true
	}
}

// clause is the fact as a rest clause (false: it says nothing of its own).
func (x actExtra) clause(n actNames) (Clause, bool) {
	c := Clause{Act: x.kind, Mechanical: x.mechanical, Parts: []Part{}}
	switch x.kind {
	case extraHeard:
		return c, false
	case extraSent:
		if x.copy != nil {
			c = copyClause(x.kind, x.copy, x.to, x.preview, n)
			c.Mechanical = x.mechanical
			break
		}
		c.Verb = "Sent"
		c.Parts = []Part{code(x.typ), text(" to "), n.actorPart(x.to)}
		if x.preview != "" {
			c.Parts = append(c.Parts, text(": "), quote(x.preview))
		}
	case extraPosted:
		c.Verb = "Posted"
		c.Parts = []Part{code(x.typ), text(" to the outside")}
		if x.preview != "" {
			c.Parts = append(c.Parts, text(": "), quote(x.preview))
		}
	case extraStatus:
		c.Verb, c.Parts = "Set its status", quoted(x.preview)
	case extraTimer:
		c.Verb = "Set a timer"
		if x.at != nil {
			c.Parts = []Part{text("for " + x.at.UTC().Format("15:04:05"))}
		}
	case extraWithdrew:
		c.Verb, c.Parts = "Withdrew", []Part{text(x.preview)}
	case extraRemembered:
		c.Verb = "Remembered"
		if x.op == "forget" {
			c.Verb = "Forgot"
		}
		c.Parts = []Part{code(x.key)}
	case extraBound:
		c.Verb, c.Parts = "Bound", []Part{code(x.key)}
	case extraCap:
		c.Verb, c.Parts, c.Tone = "Reached a cap", []Part{code(x.typ)}, "warn"
	case extraClosed:
		c = closedClause(x.count)
	case extraTold:
		c.Verb = "Told"
		c.Parts = append([]Part{n.actorPart(x.to), text(" it ")}, eventParts(x.typ, int64(x.count), "", x.preview)...)
	case extraInbox:
		c.Act, c.Verb, c.Parts = "status", "Set", inboxParts(x.inbox, text("its inbox"))
	case extraOutcome:
		c.Verb = "Ended"
		c.Parts = []Part{code(x.typ)}
		if w := endReasonWords(x.op); w != "" {
			c.Parts = append(c.Parts, text(": "+w))
		}
		if x.preview != "" {
			c.Parts = append(c.Parts, text(", "), quote(x.preview))
		}
	default:
		return c, false
	}
	return c, true
}

// detailArgs are the arguments that say what a served call was about, in
// the order one is chosen: a command, a path, a pattern, a message, an id.
var detailArgs = []string{"command", "path", "pattern", "message", "id", "url", "branch"}

// callDetail is a served call's argument that says what it was about.
func callDetail(args map[string]json.RawMessage) string {
	for _, k := range detailArgs {
		if s := stringArg(args, k); s != "" {
			return previewText(strings.SplitN(s, "\n", 2)[0])
		}
	}
	return ""
}
