package domain

import (
	"encoding/json"
	"strings"
)

// What a participant reads (docs/2026-10-04-design-access.md §4 "Decided" 1): a caller
// who does not read the ledger (Caller.ReadsLedger) reads the outbox (the
// entries the roots it reaches sent outside, each admitted by its
// audience: Caller.Admits, Caller.OutboxPayload) and the read models of the
// session as this filter gives them: the session row without its pinned
// definition, the forest it reaches with no actor state but the calls
// waiting, a park or a retry without its cause. The ledger, its follow,
// steps, logs and exchanges are the ledger readers' alone: no filter makes
// them a participant's.

// ReadFilter is a caller's reading of one session's read models.
type ReadFilter struct {
	c       Caller
	whole   bool
	visible map[string]bool // the agents the caller reaches; nil when whole
}

// ReadFilter is the filter of the caller's reads over the session's
// forest (agents: every agent of the session, as listed). A ledger reader
// reads everything whole. Anyone else reaches the forest less the
// internal roots (not exposed: IsExposed) and the roots whose gate does
// not admit the caller, and their subtrees: a root the caller holds
// neither post nor tail on (the gate's grants, which the post path asks:
// Caller.Reaches), the instances of an instanced root among them
// (docs/2026-11-06-design-exposure.md D3; model.md §4 "Route modes": a
// participant sees its own instance of a participant-keyed root, never
// another's, and no root of a role the gate does not admit).
func (c Caller) ReadFilter(agents []Agent) ReadFilter {
	f := ReadFilter{c: c, whole: c.ReadsLedger()}
	if f.whole {
		return f
	}
	var hidden []string
	for _, a := range agents {
		// an internal root (not exposed, docs/2026-11-06-design-exposure.md D3) and its
		// subtree are not the outside's to see; nor is a root, or an
		// instance, whose gate does not admit the caller
		if a.ParentID == "" && (!IsExposed(a) || !c.reachesRoot(a)) {
			hidden = append(hidden, "/"+a.ID)
		}
	}
	f.visible = make(map[string]bool, len(agents))
	for _, a := range agents {
		keep := true
		for _, h := range hidden {
			if a.Path == h || strings.HasPrefix(a.Path, h+"/") {
				keep = false
				break
			}
		}
		if keep {
			f.visible[a.ID] = true
		}
	}
	return f
}

// reachesRoot is whether the caller may see the exposed root row a: one its
// gate admits the caller to, as the grants of the session say (the post
// path's rule: post or tail on it, or on its definition for an instance).
func (c Caller) reachesRoot(a Agent) bool {
	return c.Reaches(ActionPost, a) || c.Reaches(ActionTail, a)
}

// Whole reports whether the filter passes everything (a ledger reader's).
func (f ReadFilter) Whole() bool { return f.whole }

// Reaches reports whether the caller sees agentID's own data: an agent of
// the forest it reaches.
func (f ReadFilter) Reaches(agentID string) bool { return f.whole || f.visible[agentID] }

// Instances is the instanced root rows of agents the caller may see: every
// one for a ledger reader; otherwise those it holds post or tail on.
func (f ReadFilter) Instances(agents []Agent) []Agent {
	var out []Agent
	for _, a := range agents {
		if a.ParentID != "" || a.InstanceKey == "" {
			continue
		}
		if f.whole || f.c.reachesRoot(a) {
			out = append(out, a)
		}
	}
	return out
}

// Forest is agents as the caller reads them: the ones it reaches, each
// seen (Agent).
func (f ReadFilter) Forest(agents []Agent) []Agent {
	if f.whole {
		return agents
	}
	out := make([]Agent, 0, len(agents))
	for _, a := range agents {
		if f.visible[a.ID] {
			out = append(out, f.Agent(a))
		}
	}
	return out
}

// Agent is agent a as the caller reads it: a ledger reader reads it whole;
// anyone else reads its row with a state that holds only its held calls
// (the app's state and the messages the calls wait with are the agent's
// working), each call's arguments, parameter schema and correlation kept
// only when the caller may answer it (Outbox's rule), and no meter,
// subtree or caps (spend is the operator's: Session).
func (f ReadFilter) Agent(a Agent) Agent {
	if f.whole {
		return a
	}
	a.Meter, a.Subtree, a.Caps = nil, nil, nil
	a.Projection = f.projection(a.Projection)
	hs, ok := HeldOf(a.State)
	if !ok {
		a.State = json.RawMessage(`{}`)
		return a
	}
	calls := make([]HeldCall, 0, len(hs.Calls))
	for _, c := range hs.Calls {
		c.TokenHash = ""
		if !f.c.MayAnswer(c) {
			c.Arguments, c.Params, c.Correlation = nil, nil, ""
		}
		calls = append(calls, c)
	}
	a.State = WithHeld(json.RawMessage(`{}`), &HoldState{Calls: calls})
	return a
}

// projection is an agent's projection (AgentProjection) as the caller reads
// it: each held call's arguments, parameter schema and correlation kept only
// when the caller may answer it, as the state's (Agent). One that is no
// agent's (an actor's own) is returned as it is.
func (f ReadFilter) projection(raw json.RawMessage) json.RawMessage {
	p := AgentProjectionOf(raw)
	if len(p.Held) == 0 {
		return raw
	}
	for i, c := range p.Held {
		if !f.c.MayAnswer(c) {
			c.Arguments, c.Params, c.Correlation = nil, nil, ""
		}
		p.Held[i] = c
	}
	out, err := json.Marshal(p)
	if err != nil {
		return nil
	}
	// a behavior's shown keys are the projection's too (shown.go)
	return WithShown(out, ShownOf(raw))
}

// Session is the session row as the caller reads it: a ledger reader
// reads it whole; anyone else reads no pinned definition (the params: its
// instructions, prompts, tool descriptions, module declarations and
// settings are the app's working, and name what a participant must not know,
// docs/2026-10-04-report-live-rpg-kernel.md D7) and no grants. What a client
// needs to render the conversation stays: ids, the app and its revision,
// status, the participants, the labels (control data a client filters
// and addresses instances by, never secret by contract). No meter and no
// caps: spend is the operator's (live RPG third run N9; /costs is a ledger
// reader's route), so a participant reads neither what was spent nor what
// may be. The external id is the opener's and the operators' alone (Caller.SeesExternalID).
func (f ReadFilter) Session(s Session) Session {
	if !f.c.SeesExternalID(s) {
		s.ExternalID = "" // the opener's and the operators' alone (K-65)
	}
	// another participant's subject, audience and scopes are the record's
	// (SeesIdentityOf)
	s.Participants = f.c.ParticipantsRead(s.Participants)
	if f.whole {
		return s
	}
	s.Params, s.Grants = nil, nil
	s.Meter, s.Caps = nil, nil
	return s
}

// Park is a parked agent's park as the caller reads it: a ledger reader
// reads its facts; anyone else reads that the agent is unavailable and
// nothing more (a park's error is a provider's body, a crash's text).
func (f ReadFilter) Park(p Park) Park {
	if f.whole {
		return p
	}
	return Park{}
}

// Retry is a pending retry as the caller reads it: a ledger reader reads
// its attempt and cause; anyone else that the agent will try again, and
// when.
func (f ReadFilter) Retry(r PendingRetry) PendingRetry {
	if f.whole {
		return r
	}
	return PendingRetry{DueAt: r.DueAt}
}

// OutboxPayload is an outbox entry's payload as the caller reads it:
// unchanged, but a call_waiting signal for a call the caller may not
// answer (MayAnswer) loses its arguments, its parameter schema and its
// correlation, and a connection's hold its authorize URL. What stays says that the call waits, on which tool, of
// which reason, for whom, and until when: enough for "waiting on Ana's
// roll", never what Ana is asked. A participant fact (joined, left,
// identified) loses another participant's subject and audience. A call_settled names who answered (by)
// to a caller who reads the ledger, where the decision says it; anyone
// else reads that the call is settled and how, as an answer refused at the
// door tells it only that someone else answered.
func (c Caller) OutboxPayload(kind string, payload json.RawMessage) json.RawMessage {
	if c.ReadsLedger() {
		return payload
	}
	if IsParticipantFact(kind) {
		// a participant fact names who: another participant's subject and
		// audience are the record's, not this caller's (SeesIdentityOf)
		return c.participantFactRead(payload)
	}
	if kind == OutboxCallSettled {
		var p map[string]json.RawMessage
		if json.Unmarshal(payload, &p) != nil {
			return payload
		}
		if _, ok := p["by"]; !ok {
			return payload
		}
		delete(p, "by")
		raw, err := json.Marshal(p)
		if err != nil {
			return payload
		}
		return raw
	}
	if kind != OutboxCallWaiting {
		return payload
	}
	var hc HeldCall
	if json.Unmarshal(payload, &hc) != nil || c.MayAnswer(hc) {
		return payload
	}
	var p map[string]json.RawMessage
	if json.Unmarshal(payload, &p) != nil {
		return payload
	}
	for _, k := range []string{"arguments", "params", "correlation", "url"} {
		delete(p, k)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return payload
	}
	return raw
}

// SeesIdentityOf reports whether the caller reads the subject, audience
// and scopes of participant id: a ledger reader (an operator, a service, a
// ledger.read holder, who reads the record whole), and the participant
// themself. Anyone else reads a participant as its id, role and name
// (ParticipantRead, the facts' payloads through OutboxPayload).
func (c Caller) SeesIdentityOf(id string) bool {
	return c.ReadsLedger() || (c.Participant != nil && c.Participant.ID == id)
}

// seesIdentity is SeesIdentityOf for a participant whose row is at hand:
// also the caller themself where it is no participant of the scope (an
// app's keyed open that answers an existing session), by its own subject
// and audience.
func (c Caller) seesIdentity(id, subject string, aud Audience) bool {
	if c.SeesIdentityOf(id) {
		return true
	}
	return subject != "" && subject == c.Identity.Subject && aud == c.Identity.Audience
}

// ParticipantRead is p as the caller reads it: whole when the caller sees
// its identity (SeesIdentityOf), else without its subject, audience and
// scopes. Every read that serves a participant row asks it.
func (c Caller) ParticipantRead(p Participant) Participant {
	if c.seesIdentity(p.ID, p.Subject, p.Audience) {
		return p
	}
	p.Subject, p.Audience, p.Scopes = "", "", nil
	return p
}

// ParticipantsRead is ps as the caller reads them (ParticipantRead).
func (c Caller) ParticipantsRead(ps []Participant) []Participant {
	if ps == nil {
		return nil
	}
	out := make([]Participant, len(ps))
	for i, p := range ps {
		out[i] = c.ParticipantRead(p)
	}
	return out
}

// participantFactRead is a participant fact's payload as the caller reads
// it: without the subject and audience of a participant whose identity it
// does not see. A payload that does not parse is reduced to nothing the
// caller may not read (fails closed).
func (c Caller) participantFactRead(payload json.RawMessage) json.RawMessage {
	var p map[string]json.RawMessage
	if json.Unmarshal(payload, &p) != nil {
		return json.RawMessage(`{}`)
	}
	var ev ParticipantEventPayload
	_ = json.Unmarshal(payload, &ev)
	if ev.Participant != "" && c.seesIdentity(ev.Participant, ev.Subject, ev.Audience) {
		return payload
	}
	_, hasSubject := p["subject"]
	_, hasAudience := p["audience"]
	_, hasScopes := p["scopes"]
	if !hasSubject && !hasAudience && !hasScopes {
		return payload
	}
	delete(p, "subject")
	delete(p, "audience")
	delete(p, "scopes")
	raw, err := json.Marshal(p)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}
