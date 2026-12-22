package domain

import "encoding/json"

// EndSessionTargets is what a root ending its session (model.md §7.5)
// sends a terminate: every other root of its session and each of its own
// children, not closed or closing, in rows' order. Each closes with its
// subtree (MayTerminate), so nothing below them is listed. rows are the
// session's agent rows in creation order, as the committing transaction
// reads them (ExpandEndSession).
func EndSessionTargets(self Agent, rows []Agent) []string {
	var out []string
	for _, a := range rows {
		if a.ID == self.ID || a.SessionID != self.SessionID || a.Status == AgentClosed || a.Status == AgentClosing {
			continue
		}
		if a.ParentID == "" || a.ParentID == self.ID {
			out = append(out, a.ID)
		}
	}
	return out
}

// EndSessionSend is the terminate a root that ends its session (model.md
// §7.5) sends to its session, AddressEndSession, rather than to a list of
// rows it read: the store that commits it turns it, in the commit's own
// transaction, into a terminate to each of EndSessionTargets over the
// session's rows as they are there (ExpandEndSession), so a root opened
// after the ending turn read anything is ended too. reason is the
// terminate's ("" for terminated).
func EndSessionSend(reason string) Send {
	if reason == "" {
		reason = EndReasonTerminated
	}
	body, _ := json.Marshal(map[string]string{"reason": reason})
	return Send{To: AddressEndSession, Type: string(KindTerminate), Body: body}
}

// EndSessionSendID is the id of the terminate to target that a commit's
// i-th send (0-based), an EndSessionSend, becomes: unique, and the same in
// every store.
func EndSessionSendID(agentID string, epoch int64, step, i int, target string) string {
	return SendID(agentID, epoch, step, i) + "/" + target
}

// ExpandEndSession is sends with each EndSessionSend replaced, in place, by
// a terminate to each of EndSessionTargets(from, rows), rows the session's
// agent rows in creation order as the committing transaction reads them
// (read only when a send names AddressEndSession).
// Each carries the send's body, trace and speaker and EndSessionSendID's
// id; a target the commit already sends a terminate is not sent a second.
// A sender that does not end its session (Agent.EndsSession) holds no such
// address (conflict.not_addressable). Every store calls it before the
// address rule (CheckSends); sends without one come back as they are. An
// actor send the commit left without an id keeps the one its place among
// the sends as written gives it (SendID), so the ends' terminates shift no
// later send's id: the id is the same in every store, and does not depend
// on how many roots the end reached.
func ExpandEndSession(from Agent, epoch int64, step int, sends []Send, rows func() ([]Agent, error)) ([]Send, error) {
	found := false
	sent := map[string]bool{}
	for _, s := range sends {
		found = found || s.To == AddressEndSession
		if s.IsTerminate(from.ID) {
			sent[string(s.To)] = true
		}
	}
	if !found {
		return sends, nil
	}
	if !from.EndsSession() {
		return nil, NotAddressable(from.ID, AddressEndSession)
	}
	all, err := rows()
	if err != nil {
		return nil, err
	}
	targets := EndSessionTargets(from, all)
	out := make([]Send, 0, len(sends)+len(targets))
	for i, s := range sends {
		if s.To != AddressEndSession {
			if s.ID == "" && s.To.IsActor() {
				s.ID = SendID(from.ID, epoch, step, i)
			}
			out = append(out, s)
			continue
		}
		body := s.Body
		if len(body) == 0 || string(body) == "null" {
			body = json.RawMessage(`{"reason":"` + EndReasonTerminated + `"}`)
		}
		for _, id := range targets {
			if sent[id] {
				continue
			}
			sent[id] = true
			out = append(out, Send{To: Address(id), Type: string(KindTerminate), Body: body, Trace: s.Trace,
				ID: EndSessionSendID(from.ID, epoch, step, i, id), Speaker: CloneSpeaker(s.Speaker)})
		}
	}
	return out, nil
}
